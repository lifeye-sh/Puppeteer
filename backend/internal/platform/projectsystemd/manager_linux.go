//go:build linux

package projectsystemd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const unitDirectory = "/etc/systemd/system"
const properties = "Id,Names,LoadState,ActiveState,SubState,FragmentPath,DropInPaths,NeedDaemonReload,MainPID,ControlPID,Job,UnitFileState,Result,InvocationID,NRestarts,Transient,ControlGroup"

type lockedRoot struct {
	root *os.Root
	dir  *os.File
}

func (l *lockedRoot) close() { l.dir.Close(); l.root.Close() }
func acquire(ctx context.Context) (*lockedRoot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if os.Geteuid() != 0 {
		return nil, ErrDenied
	}
	st, err := os.Lstat(unitDirectory)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, ErrExternal
	}
	root, err := os.OpenRoot(unitDirectory)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	l := &lockedRoot{root, dir}
	for {
		if err = ctx.Err(); err != nil {
			l.close()
			return nil, err
		}
		err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			l.close()
			return nil, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			l.close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

type cappedOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	left := 256<<10 - b.Len()
	if len(p) > left {
		p = p[:left]
		b.overflow = true
	}
	b.Buffer.Write(p)
	return n, nil
}
func command(ctx context.Context, args ...string) ([]byte, error) {
	call, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(call, "/usr/bin/systemctl", args...)
	cmd.Env = []string{"LANG=C", "LC_ALL=C", "SYSTEMD_PAGER=cat", "SYSTEMD_COLORS=0"}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var output cappedOutput
	cmd.Stdout = &output
	err := cmd.Run()
	if call.Err() != nil {
		return nil, call.Err()
	}
	if output.overflow {
		return nil, ErrExternal
	}
	return output.Bytes(), err
}
func show(ctx context.Context, name string) (Snapshot, map[string]string, error) {
	var s Snapshot
	raw, runErr := command(ctx, "show", "--no-pager", "--property="+properties, "--", name)
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || m[key] != "" {
			return s, nil, ErrExternal
		}
		if _, exists := m[key]; exists {
			return s, nil, ErrExternal
		}
		m[key] = value
	}
	for _, key := range strings.Split(properties, ",") {
		if _, ok := m[key]; !ok {
			return s, nil, errors.Join(ErrExternal, runErr)
		}
	}
	if runErr != nil && m["LoadState"] != "not-found" {
		return s, nil, runErr
	}
	if m["Id"] != name || m["NeedDaemonReload"] != "yes" && m["NeedDaemonReload"] != "no" {
		return s, nil, ErrExternal
	}
	s = Snapshot{Name: name, LoadState: m["LoadState"], ActiveState: m["ActiveState"], SubState: m["SubState"], FragmentPath: m["FragmentPath"], UnitFileState: m["UnitFileState"], Result: m["Result"], InvocationID: m["InvocationID"], ControlGroup: m["ControlGroup"], NeedDaemonReload: m["NeedDaemonReload"] == "yes", Job: m["Job"]}
	for key, target := range map[string]*uint64{"MainPID": &s.MainPID, "ControlPID": &s.ControlPID, "NRestarts": &s.NRestarts} {
		n, err := strconv.ParseUint(m[key], 10, 64)
		if err != nil {
			return s, nil, ErrExternal
		}
		*target = n
	}
	return s, m, nil
}
func (l *lockedRoot) verify(r Receipt) error {
	if !r.valid() {
		return ErrInvalid
	}
	f, err := l.root.OpenFile(r.Identity.ServiceName(), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0644 || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || !ok || owner.Uid != 0 || owner.Nlink != 1 || st.Size() < 1 || st.Size() > maxDefinition {
		return ErrExternal
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxDefinition+1))
	if err != nil {
		return err
	}
	if len(raw) > maxDefinition || digest(raw) != r.SHA256 || !bytes.HasPrefix(raw, []byte(r.Identity.header())) {
		return ErrConflict
	}
	return nil
}
func (l *lockedRoot) inspect(ctx context.Context, r Receipt) (Snapshot, error) {
	var s Snapshot
	if err := l.verify(r); err != nil {
		return s, err
	}
	s, m, err := show(ctx, r.Identity.ServiceName())
	if err != nil {
		return s, err
	}
	if s.LoadState == "not-found" {
		return s, nil
	} // Installed on disk; caller must explicitly reload.
	if s.LoadState != "loaded" || s.FragmentPath != unitDirectory+"/"+s.Name || m["DropInPaths"] != "" || m["Transient"] != "no" || m["Names"] != s.Name {
		return s, ErrExternal
	}
	return s, nil
}
func ready(s Snapshot) bool {
	return s.LoadState == "loaded" && !s.NeedDaemonReload && s.Job == "" && s.ControlPID == 0
}
func quiet(s Snapshot) bool {
	return ready(s) && (s.ActiveState == "inactive" || s.ActiveState == "failed") && s.MainPID == 0 && s.ControlGroup == ""
}
func (l *lockedRoot) save(d Definition, exclusive bool) (err error) {
	var token [16]byte
	if _, err = rand.Read(token[:]); err != nil {
		return err
	}
	tmp := ".nt-pdr-" + hex.EncodeToString(token[:]) + ".tmp"
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, l.root.Remove(tmp))
		}
	}()
	if err = f.Chmod(0644); err != nil {
		f.Close()
		return err
	}
	_, writeErr := f.WriteString(d.Content)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err = errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	name := d.Receipt.Identity.ServiceName()
	if exclusive {
		err = unix.Renameat2(int(l.dir.Fd()), tmp, int(l.dir.Fd()), name, unix.RENAME_NOREPLACE)
	} else {
		err = l.root.Rename(tmp, name)
	}
	if err != nil {
		return err
	}
	owned = false
	if err = l.dir.Sync(); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}
func checkAccount(s Spec) error {
	u, err := user.Lookup(s.User)
	if err != nil {
		return ErrDenied
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil || uid == 0 {
		return ErrDenied
	}
	gid := u.Gid
	if s.Group != "" {
		g, err := user.LookupGroup(s.Group)
		if err != nil {
			return ErrDenied
		}
		gid = g.Gid
	}
	n, err := strconv.ParseUint(gid, 10, 32)
	if err != nil || n == 0 {
		return ErrDenied
	}
	return nil
}
func (l *lockedRoot) reload(ctx context.Context, r Receipt) (Snapshot, error) {
	s, err := l.inspect(ctx, r)
	if err != nil {
		return s, err
	}
	if s.Job != "" || s.ControlPID != 0 {
		return s, ErrBusy
	}
	if _, err = command(ctx, "daemon-reload"); err != nil {
		return s, errors.Join(ErrUncertain, err)
	}
	s, err = l.inspect(ctx, r)
	if err != nil || s.LoadState != "loaded" || s.NeedDaemonReload {
		return s, errors.Join(ErrUncertain, err)
	}
	return s, nil
}
func Install(ctx context.Context, spec Spec) (Receipt, error) {
	d, err := Render(spec)
	if err != nil {
		return Receipt{}, err
	}
	if err = checkAccount(spec); err != nil {
		return Receipt{}, err
	}
	l, err := acquire(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer l.close()
	if _, err = l.root.Lstat(d.Receipt.Identity.ServiceName()); err == nil {
		s, e := l.inspect(ctx, d.Receipt)
		if e != nil {
			return Receipt{}, e
		}
		if s.LoadState != "loaded" || s.NeedDaemonReload {
			return d.Receipt, ErrUncertain
		}
		return d.Receipt, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Receipt{}, err
	}
	s, _, err := show(ctx, d.Receipt.Identity.ServiceName())
	if err != nil {
		return Receipt{}, err
	}
	if s.LoadState != "not-found" {
		return Receipt{}, ErrExternal
	}
	if err = ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if err = l.save(d, true); err != nil {
		return d.Receipt, err
	}
	if _, err = l.reload(ctx, d.Receipt); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	return d.Receipt, nil
}
func Replace(ctx context.Context, old Receipt, spec Spec) (Receipt, error) {
	d, err := Render(spec)
	if err != nil || !old.valid() || old.Identity != spec.Identity {
		return Receipt{}, ErrInvalid
	}
	if err = checkAccount(spec); err != nil {
		return Receipt{}, err
	}
	l, err := acquire(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer l.close()
	s, err := l.inspect(ctx, old)
	if err != nil {
		return Receipt{}, err
	}
	if !quiet(s) {
		return Receipt{}, ErrBusy
	}
	if err = ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if err = l.save(d, false); err != nil {
		return d.Receipt, err
	}
	if _, err = l.reload(ctx, d.Receipt); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	return d.Receipt, nil
}
func Inspect(ctx context.Context, r Receipt) (Snapshot, error) {
	l, err := acquire(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer l.close()
	return l.inspect(ctx, r)
}
func Reload(ctx context.Context, r Receipt) (Snapshot, error) {
	l, err := acquire(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer l.close()
	return l.reload(ctx, r)
}
func Start(ctx context.Context, r Receipt) (Snapshot, error) { return change(ctx, r, "start", false) }
func Stop(ctx context.Context, r Receipt) (Snapshot, error)  { return change(ctx, r, "stop", false) }
func SetEnabled(ctx context.Context, r Receipt, enabled bool) (Snapshot, error) {
	return change(ctx, r, "enabled", enabled)
}
func change(ctx context.Context, r Receipt, action string, enabled bool) (Snapshot, error) {
	l, err := acquire(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer l.close()
	s, err := l.inspect(ctx, r)
	if err != nil {
		return s, err
	}
	if !ready(s) {
		return s, ErrBusy
	}
	args := []string{}
	switch action {
	case "start":
		if s.ActiveState == "active" && s.SubState == "running" && s.MainPID > 0 {
			return s, nil
		}
		if !quiet(s) {
			return s, ErrBusy
		}
		args = []string{"start", "--job-mode=fail", "--", s.Name}
	case "stop":
		if quiet(s) {
			return s, nil
		}
		args = []string{"stop", "--job-mode=fail", "--", s.Name}
	case "enabled":
		if s.UnitFileState != "enabled" && s.UnitFileState != "disabled" {
			return s, ErrExternal
		}
		verb := "disable"
		if enabled {
			verb = "enable"
		}
		if enabled == (s.UnitFileState == "enabled") {
			return s, nil
		}
		args = []string{verb, "--", s.Name}
	default:
		return s, ErrInvalid
	}
	if _, err = command(ctx, args...); err != nil {
		return s, errors.Join(ErrUncertain, err)
	}
	s, err = l.inspect(ctx, r)
	if err != nil {
		return s, errors.Join(ErrUncertain, err)
	}
	if action == "start" && (!ready(s) || s.ActiveState != "active" || s.SubState != "running" || s.MainPID == 0) || action == "stop" && !quiet(s) || action == "enabled" && (enabled != (s.UnitFileState == "enabled")) {
		return s, ErrFailed
	}
	return s, nil
}
