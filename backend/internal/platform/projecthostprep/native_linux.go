package projecthostprep

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

type linuxJournal struct{ root *os.Root }

func InitDirectory(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir || os.Geteuid() != 0 {
		return ErrInvalid
	}
	if e := safeDirectory(filepath.Dir(dir), false); e != nil {
		return e
	}
	return os.Mkdir(dir, 0700)
}
func safeDirectory(dir string, private bool) error {
	for p := dir; ; p = filepath.Dir(p) {
		st, e := os.Lstat(p)
		if e != nil {
			return e
		}
		raw, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.IsDir() || raw.Uid != 0 || st.Mode().Perm()&022 != 0 && st.Mode()&os.ModeSticky == 0 || private && p == dir && st.Mode().Perm()&077 != 0 {
			return ErrSource
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return nil
}
func openJournal(dir string) (journal, error) {
	if os.Geteuid() != 0 {
		return nil, ErrSource
	}
	if e := safeDirectory(dir, true); e != nil {
		return nil, e
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	return linuxJournal{r}, nil
}
func (j linuxJournal) close() error { return j.root.Close() }
func (j linuxJournal) read(name string) ([]byte, error) {
	s, e := j.root.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !s.Mode().IsRegular() || s.Mode().Perm()&077 != 0 || s.Size() > 4096 {
		return nil, ErrSource
	}
	return j.root.ReadFile(name)
}
func (j linuxJournal) create(name string, b []byte) error {
	f, e := j.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	e = errors.Join(e, f.Sync(), f.Close())
	if e != nil {
		return e
	}
	d, e := j.root.Open(".")
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func bootID(_ context.Context) (string, error) {
	b, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil {
		return "", e
	}
	return nativeBoot(string(b))
}
func deb(ctx context.Context, path string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, path, args...)
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "DEBIAN_FRONTEND=noninteractive"}
	b, e := c.Output()
	return strings.TrimSpace(string(b)), e
}
func inspect(ctx context.Context, l Local) (string, error) {
	got, e := deb(ctx, "/usr/bin/dpkg-query", "-W", "-f=${db:Status-Status}\t${Version}", l.Scope.Package)
	var status *exec.ExitError
	if errors.As(e, &status) && status.ExitCode() == 1 {
		return "missing", nil
	}
	if e != nil {
		return "", e
	}
	if got == "installed\t"+l.Scope.Version {
		if _, e = os.Stat("/run/reboot-required"); e == nil {
			return "waiting_restart", nil
		} else if !os.IsNotExist(e) {
			return "", e
		}
		return "ready", nil
	}
	return "missing", nil
}
func verifyPackage(ctx context.Context, l Local, source string) error {
	s, e := os.Lstat(source)
	if e != nil {
		return e
	}
	owner, ok := s.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || owner.Nlink != 1 || !s.Mode().IsRegular() || s.Mode().Perm()&022 != 0 {
		return ErrSource
	}
	for _, v := range []struct{ field, want string }{{"Package", l.Scope.Package}, {"Version", l.Scope.Version}} {
		got, e := deb(ctx, "/usr/bin/dpkg-deb", "-f", source, v.field)
		if e != nil || got != v.want {
			return ErrSource
		}
	}
	arch, e := deb(ctx, "/usr/bin/dpkg", "--print-architecture")
	if e != nil {
		return e
	}
	got, e := deb(ctx, "/usr/bin/dpkg-deb", "-f", source, "Architecture")
	if e != nil || (got != "all" && got != arch) {
		return ErrSource
	}
	_, e = deb(ctx, "/usr/bin/dpkg", "--simulate", "--refuse-downgrade", "--install", source)
	return e
}
func install(ctx context.Context, l Local, source string) (string, error) {
	c := exec.CommandContext(ctx, "/usr/bin/dpkg", "--refuse-downgrade", "--force-confold", "--install", source)
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "DEBIAN_FRONTEND=noninteractive"}
	if e := c.Run(); e != nil {
		return "", ErrSource
	}
	if _, e := os.Stat("/run/reboot-required"); e == nil {
		return "waiting_restart", nil
	} else if !os.IsNotExist(e) {
		return "", e
	}
	return "installed", nil
}
