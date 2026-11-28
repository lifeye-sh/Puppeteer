//go:build linux

package projectservicejob

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path"
	"path/filepath"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strings"
	"syscall"
)

func checkedDirectory(name string) error {
	resolved, e := filepath.EvalSymlinks(name)
	if e != nil || resolved != name {
		return ErrScope
	}
	for dir := name; ; dir = filepath.Dir(dir) {
		f, e := os.OpenFile(dir, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
		if e != nil {
			return e
		}
		st, e := f.Stat()
		if e == nil {
			native, ok := st.Sys().(*syscall.Stat_t)
			if !ok || native.Uid != 0 || !st.IsDir() || st.Mode()&0022 != 0 || st.Mode()&0001 == 0 {
				e = ErrScope
			}
			if dir == name && (!ok || native.Gid != 0 || st.Mode().Perm() != 0755) {
				e = ErrScope
			}
		}
		for _, key := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
			if e != nil {
				break
			}
			_, acl := unix.Fgetxattr(int(f.Fd()), key, nil)
			if !errors.Is(acl, unix.ENODATA) && !errors.Is(acl, unix.ENOTSUP) {
				e = ErrScope
			}
		}
		f.Close()
		if e != nil {
			return e
		}
		if dir == "/" {
			break
		}
	}
	return nil
}
func availableDisk(name string, required uint64, executable bool) (uint64, error) {
	var st unix.Statfs_t
	if e := unix.Statfs(name, &st); e != nil {
		return 0, e
	}
	if st.Flags&unix.ST_RDONLY != 0 || executable && st.Flags&unix.ST_NOEXEC != 0 || st.Bsize <= 0 || st.Bavail < uint64(required/uint64(st.Bsize)+1) {
		return 0, ErrScope
	}
	return st.Bavail * uint64(st.Bsize), nil
}
func artifactPaths(ctx context.Context, s Scope, q Request, data []byte) (artifactzip.Info, error) {
	files := map[string]artifactzip.Entry{}
	entrypoint := strings.TrimPrefix(q.Spec.Executable, s.PublicationParent+"/current/")
	info, e := artifactzip.Walk(ctx, data, func(entry artifactzip.Entry, reader io.Reader) error {
		if !entry.Directory && entry.Path == entrypoint {
			prefix, err := io.ReadAll(io.LimitReader(reader, artifactzip.ELFPrefixSize))
			if err != nil {
				return err
			}
			if bytes.HasPrefix(prefix, []byte("\x7fELF")) {
				loader, err := artifactzip.ELFInterpreter(prefix, uint64(entry.Size))
				if err != nil {
					return err
				}
				if loader != "" {
					arch, _ := artifactzip.LinuxLoader(loader)
					if arch == "" || arch != q.Files.Platform.Architecture {
						return ErrScope
					}
					st, err := os.Stat(loader)
					if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0005 != 0005 {
						return ErrScope
					}
				}
			}
		}
		files[entry.Path] = entry
		for parent := path.Dir(entry.Path); parent != "."; parent = path.Dir(parent) {
			if _, ok := files[parent]; !ok {
				files[parent] = artifactzip.Entry{Path: parent, Directory: true}
			}
		}
		return nil
	})
	if e != nil || int64(len(data)) != q.Files.ArtifactSize || info.SHA256 != q.Files.ArtifactSHA256 {
		return info, ErrInvalid
	}
	prefix := s.PublicationParent + "/current"
	if q.Spec.WorkingDirectory != prefix {
		v, ok := files[strings.TrimPrefix(q.Spec.WorkingDirectory, prefix+"/")]
		if !ok || !v.Directory {
			return info, ErrInvalid
		}
	}
	if strings.HasPrefix(q.Spec.Executable, prefix+"/") {
		v, ok := files[strings.TrimPrefix(q.Spec.Executable, prefix+"/")]
		if !ok || v.Directory || v.Mode&0111 == 0 {
			return info, ErrInvalid
		}
	}
	for _, arg := range q.Spec.Arguments {
		if strings.HasPrefix(arg, prefix+"/") {
			if _, ok := files[strings.TrimPrefix(arg, prefix+"/")]; !ok {
				return info, ErrInvalid
			}
		}
	}
	return info, nil
}

// Preflight inspects prerequisites under the deployment lock, without writing
// files, reserving a revision, installing runtimes or invoking the application.
func Preflight(ctx context.Context, root *os.Root, s Scope, q Request, data []byte) ([]PreflightCheck, error) {
	if q.Validate(s) != nil {
		return nil, ErrInvalid
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	journal, e := read(root, s)
	if e != nil {
		return nil, e
	}
	codes := preflightCodes(q)
	checks := make([]PreflightCheck, len(codes))
	for i, code := range codes {
		checks[i].Code = code
	}
	idle := !journal.operationBlocked() && journal.Revision == q.Files.ExpectedRevision && q.Files.Binding.LeaseEpoch > journal.Epoch && len(journal.Records) < maxRecords
	var installed *Version
	if len(journal.Records) > 0 {
		last := journal.Records[len(journal.Records)-1]
		idle = idle && last.State != projectrunner.Unknown && last.State != projectrunner.Running
		installed = last.Installed
	}
	checks[0].Passed = idle
	checks[1].Passed = checkAccount(s) == nil
	checks[2].Passed = checkedDirectory(s.PublicationParent) == nil
	info, e := artifactPaths(ctx, s, q, data)
	checks[3].Passed = e == nil
	prefix := s.PublicationParent + "/current/"
	if strings.HasPrefix(q.Spec.Executable, prefix) {
		checks[4].Passed = checks[3].Passed
	} else {
		e = runtimeAccessible(q.Spec.Executable, s.GID)
		checks[4].Passed = e == nil
	}
	if checks[3].Passed && checks[2].Passed {
		required := uint64(info.ExpandedSize)*2 + (32 << 20)
		_, privateErr := availableDisk(root.Name(), required, false)
		_, publicErr := availableDisk(s.PublicationParent, required, true)
		checks[5].Passed = privateErr == nil && publicErr == nil
	}
	if s.EnvironmentOnly {
		return checks, ctx.Err()
	}
	checks[6].Passed = idle && (installed == nil || (nativeDriver{}).Verify(ctx, s, *installed) == nil)
	if idle && checks[1].Passed {
		var previous *projectsystemd.Receipt
		if installed != nil {
			previous = &installed.Definition
		}
		checks[7].Passed = projectsystemd.CheckTarget(ctx, s.identity(), previous) == nil
	}
	if q.Spec.PersistentData {
		checks[8].Passed = checkStateDirectory(ctx, s, stateDirectoryKnown(journal)) == nil
	}
	return checks, ctx.Err()
}
