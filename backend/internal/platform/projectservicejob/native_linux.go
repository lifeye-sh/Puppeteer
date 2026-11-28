//go:build linux

package projectservicejob

import (
	"context"
	"golang.org/x/sys/unix"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strconv"
	"strings"
	"syscall"
)

type nativeDriver struct{ environment []byte }

func checkAccount(s Scope) error {
	if os.Geteuid() != 0 {
		return ErrScope
	}
	u, e := user.Lookup(s.User)
	if e != nil {
		return e
	}
	g, e := user.LookupGroup(s.Group)
	if e != nil {
		return e
	}
	if u.Uid != strconv.FormatUint(uint64(s.UID), 10) || g.Gid != strconv.FormatUint(uint64(s.GID), 10) {
		return ErrScope
	}
	return nil
}

// Verify the resolved runtime and every ancestor are root owned and immutable
// to application accounts. Root-admin package updates remain a trusted action.
func trustedRuntime(name string) error {
	resolved, e := filepath.EvalSymlinks(name)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(resolved, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return e
	}
	native, ok := st.Sys().(*syscall.Stat_t)
	if !ok || native.Uid != 0 || !st.Mode().IsRegular() || st.Mode()&0022 != 0 || st.Mode()&0111 == 0 {
		return ErrScope
	}
	for parent := filepath.Dir(resolved); ; parent = filepath.Dir(parent) {
		st, e = os.Stat(parent)
		if e != nil {
			return e
		}
		native, ok = st.Sys().(*syscall.Stat_t)
		if !ok || native.Uid != 0 || !st.IsDir() || st.Mode()&0022 != 0 {
			return ErrScope
		}
		if parent == "/" {
			break
		}
	}
	return nil
}

// An isolated runtime publication is root-owned and traversable only by its
// service group. Check access using the configured primary GID for every path.
func runtimeAccessible(name string, gid uint32) error {
	if err := trustedRuntime(name); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	for p := resolved; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return ErrScope
		}
		required := os.FileMode(1)
		if p == resolved {
			required = 5
		}
		if st.Gid == gid {
			required <<= 3
		}
		if info.Mode().Perm()&required != required {
			return ErrScope
		}
		if p == "/" {
			return nil
		}
	}
}
func (driver nativeDriver) Prepare(ctx context.Context, root *os.Root, s Scope, q Request, data []byte) (Version, error) {
	var v Version
	if s.EnvironmentOnly {
		info, e := artifactPaths(ctx, s, q, data)
		if e != nil {
			return v, e
		}
		if e := checkedDirectory(s.PublicationParent); e != nil {
			return v, e
		}
		required := uint64(info.ExpandedSize)*2 + (32 << 20)
		if _, e = availableDisk(root.Name(), required, false); e != nil {
			return v, e
		}
		if _, e = availableDisk(s.PublicationParent, required, true); e != nil {
			return v, e
		}
	}
	if q.Spec.PersistentData {
		journal, e := read(root, s)
		if e != nil {
			return v, e
		}
		if e = checkStateDirectory(ctx, s, stateDirectoryKnown(journal)); e != nil {
			return v, e
		}
		if e = checkStateEnvironment(q, driver.environment); e != nil {
			return v, e
		}
	}
	if e := checkAccount(s); e != nil {
		return v, e
	}
	candidates, e := root.OpenRoot("candidates")
	if e != nil {
		return v, e
	}
	defer candidates.Close()
	receipt, e := projectfiles.Stage(ctx, candidates, projectfiles.Input{AttemptID: q.Files.Binding.RequestID, ArtifactSHA256: q.Files.ArtifactSHA256}, data)
	if e != nil {
		return v, e
	}
	parent, e := os.OpenRoot(s.PublicationParent)
	if e != nil {
		return v, e
	}
	defer parent.Close()
	published, e := projectpublish.Provision(ctx, parent, s.binding())
	if e != nil {
		return v, e
	}
	defer published.Close()
	pub, e := projectpublish.Publish(ctx, candidates, published, s.binding(), receipt)
	if e != nil {
		return v, e
	}
	source := s.PublicationParent + "/current"
	target := path.Join(s.PublicationParent, s.binding().Directory(), pub.Payload())
	replace := func(value string) string {
		if value == source || strings.HasPrefix(value, source+"/") {
			return target + strings.TrimPrefix(value, source)
		}
		return value
	}
	spec := q.Spec
	if e = q.VerifyEnvironment(driver.environment); e != nil {
		return v, e
	}
	if q.EnvironmentSize > 0 {
		spec.EnvironmentFile, e = writeEnvironment(ctx, root, q, driver.environment)
		if e != nil {
			return v, e
		}
	}
	spec.Arguments = append([]string{}, q.Spec.Arguments...)
	spec.Executable = replace(spec.Executable)
	spec.WorkingDirectory = replace(spec.WorkingDirectory)
	for i, arg := range spec.Arguments {
		spec.Arguments[i] = replace(arg)
	}
	if spec.Executable == q.Spec.Executable {
		if e = runtimeAccessible(spec.Executable, s.GID); e != nil {
			return v, e
		}
	}
	definition, e := projectsystemd.Render(spec)
	if e != nil {
		return v, e
	}
	v = Version{Spec: spec, Definition: definition.Receipt, Publication: pub, Health: q.Health, Enabled: q.Enabled, EnvironmentSHA256: q.EnvironmentSHA256, EnvironmentSize: q.EnvironmentSize}
	return v, nil
}
func (nativeDriver) Verify(ctx context.Context, s Scope, v Version) error {
	if !v.valid(s) {
		return ErrInvalid
	}
	if e := checkAccount(s); e != nil {
		return e
	}
	if v.Spec.PersistentData {
		if e := checkStateDirectory(ctx, s, true); e != nil {
			return e
		}
	}
	if e := verifyEnvironment(ctx, v); e != nil {
		return e
	}
	root, e := os.OpenRoot(path.Join(s.PublicationParent, s.binding().Directory()))
	if e != nil {
		return e
	}
	defer root.Close()
	return projectpublish.Verify(ctx, root, v.Publication)
}
func (nativeDriver) Install(c context.Context, s projectsystemd.Spec) (projectsystemd.Receipt, error) {
	return projectsystemd.Install(c, s)
}
func (nativeDriver) Replace(c context.Context, r projectsystemd.Receipt, s projectsystemd.Spec) (projectsystemd.Receipt, error) {
	return projectsystemd.Replace(c, r, s)
}
func (nativeDriver) Start(c context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Start(c, r)
}
func (nativeDriver) Stop(c context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Stop(c, r)
}
func (nativeDriver) Enable(c context.Context, r projectsystemd.Receipt, v bool) (projectsystemd.Snapshot, error) {
	return projectsystemd.SetEnabled(c, r, v)
}
func (nativeDriver) Health(ctx context.Context, v Version) error {
	before, e := projectsystemd.Inspect(ctx, v.Definition)
	if e != nil {
		return e
	}
	if before.ActiveState != "active" || before.MainPID == 0 || before.Job != "" {
		return projectprocess.ErrHealth
	}
	if v.Health.Kind != "none" {
		if e = projectprocess.WaitHealthy(ctx, v.Health); e != nil {
			return e
		}
	}
	after, e := projectsystemd.Inspect(ctx, v.Definition)
	if e != nil {
		return e
	}
	if after.ActiveState != "active" || after.MainPID == 0 || after.InvocationID != before.InvocationID || after.MainPID != before.MainPID || after.Job != "" {
		return projectprocess.ErrHealth
	}
	return nil
}
