//go:build linux

package projectprocess

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func start(ctx context.Context, payload *os.Root, spec Spec) (*Process, error) {
	if !spec.Health.valid() {
		return nil, ErrInvalid
	}
	dir, binary, err := openProgram(ctx, payload, spec)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	p := &Process{cancel: cancel, done: make(chan struct{})}
	ready := make(chan error, 1)
	go p.run(lifetime, dir, binary, spec, ready)
	if err = <-ready; err != nil {
		p.Stop()
		return nil, err
	}
	return p, nil
}

func openProgram(ctx context.Context, payload *os.Root, spec Spec) (*os.File, *os.File, error) {
	if !spec.validProgram() || payload == nil {
		return nil, nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if os.Geteuid() == 0 {
		return nil, nil, ErrPrivilege
	}
	dir, err := payload.Open(".")
	if err != nil {
		return nil, nil, ErrStart
	}
	st, err := dir.Stat()
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		dir.Close()
		return nil, nil, ErrInvalid
	}
	var binary *os.File
	if spec.PayloadExecutable != "" {
		binary, err = payload.OpenFile(spec.PayloadExecutable, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	} else {
		binary, err = os.OpenFile(spec.Executable, os.O_RDONLY|unix.O_NONBLOCK, 0)
	}
	if err != nil {
		dir.Close()
		return nil, nil, ErrStart
	}
	st, err = binary.Stat()
	var magic [4]byte
	_, readErr := binary.ReadAt(magic[:], 0)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid) != 0 || readErr != nil || string(magic[:]) != "\x7fELF" {
		dir.Close()
		binary.Close()
		return nil, nil, ErrStart
	}
	return dir, binary, nil
}

func foregroundCommand(dir, binary *os.File, spec Spec) *exec.Cmd {
	cmd := exec.Command("/proc/self/fd/4", spec.Arguments...)
	// Interpreters may derive installation paths from argv[0]. Pin execution
	// through the descriptor while preserving the configured program name.
	if spec.Executable != "" {
		cmd.Args[0] = spec.Executable
	} else {
		cmd.Args[0] = spec.PayloadExecutable
	}
	// Go changes directory before remapping ExtraFiles. Use the inherited
	// parent descriptor for chdir, not the future child descriptor number.
	cmd.Dir = "/proc/self/fd/" + strconv.Itoa(int(dir.Fd()))
	cmd.ExtraFiles = []*os.File{dir, binary}
	cmd.Env = append([]string{}, spec.Environment...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	return cmd
}

func (p *Process) run(ctx context.Context, dir, binary *os.File, spec Spec, ready chan<- error) {
	result := Result{ExitCode: -1}
	defer func() { p.cancel(); p.result = result; close(p.done) }()
	defer dir.Close()
	defer binary.Close()
	// Pdeathsig follows the creating OS thread. Keep it alive through reaping.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd := foregroundCommand(dir, binary, spec)
	if err := ctx.Err(); err != nil {
		result.Err = err
		ready <- err
		return
	}
	if err := cmd.Start(); err != nil {
		result.Err = ErrStart
		ready <- ErrStart
		return
	}
	dir.Close()
	binary.Close()
	exited := observeExit(cmd)
	startup, cancelHealth := context.WithTimeout(ctx, spec.StartTimeout)
	health := make(chan error, 1)
	go func() { health <- WaitHealthy(startup, spec.Health) }()
	observed := false
	healthReceived := false
	var observeErr error
	select {
	case observeErr = <-exited:
		observed = true
		result.Err = ErrExited
	case err := <-health:
		healthReceived = true
		if err != nil {
			result.Err = err
		} else {
			select {
			case observeErr = <-exited:
				observed = true
				result.Err = ErrExited
			default:
				result.Ready = true
			}
		}
	case <-startup.Done():
		result.Err = startup.Err()
	}
	startupErr := startup.Err()
	cancelHealth()
	if !healthReceived {
		<-health
	}
	if err := ctx.Err(); err != nil {
		result.Ready = false
		result.Err = err
	}
	if result.Ready && startupErr != nil {
		result.Ready = false
		result.Err = startupErr
	}
	if result.Ready {
		ready <- nil
		select {
		case observeErr = <-exited:
			observed = true
			result.Err = ErrExited
		case <-ctx.Done():
			result.Err = ctx.Err()
		}
	}
	reapGroup(cmd, spec.StopTimeout, exited, observed, observeErr, &result)
	if !result.Ready {
		ready <- result.Err
	}
}

// Observe without reaping: the leader PID stays reserved until group cleanup
// finishes, preventing signals to a reused process-group ID.
func observeExit(cmd *exec.Cmd) <-chan error {
	exited := make(chan error, 1)
	go func() {
		var info unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
			if !errors.Is(err, unix.EINTR) {
				exited <- err
				return
			}
		}
	}()
	return exited
}

func reapGroup(cmd *exec.Cmd, stopTimeout time.Duration, exited <-chan error, observed bool, observeErr error, result *Result) {
	if !observed {
		if err := unix.Kill(-cmd.Process.Pid, unix.SIGTERM); err != nil && !errors.Is(err, unix.ESRCH) {
			result.Err = errors.Join(result.Err, ErrCleanup)
		}
		timer := time.NewTimer(stopTimeout)
		select {
		case observeErr = <-exited:
		case <-timer.C:
			result.Forced = true
			if err := unix.Kill(-cmd.Process.Pid, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
				result.Err = errors.Join(result.Err, ErrCleanup)
			}
			observeErr = <-exited
		}
		timer.Stop()
	}
	if observeErr == nil {
		// Kill any descendants still in this group before releasing leader PID.
		if err := unix.Kill(-cmd.Process.Pid, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
			result.Err = errors.Join(result.Err, ErrCleanup)
		}
	} else {
		result.Err = errors.Join(result.Err, ErrCleanup)
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	} else {
		result.Err = errors.Join(result.Err, ErrCleanup)
	}
}
