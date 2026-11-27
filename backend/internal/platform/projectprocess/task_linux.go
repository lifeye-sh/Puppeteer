//go:build linux

package projectprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"time"
)

// RunTask runs one explicitly selected foreground program to completion under
// the caller's identity. The caller supplies the timeout through ctx and
// applies the task contract to a normal exit code. Writers must return
// promptly; their contents and retention limits belong to the caller.
func RunTask(ctx context.Context, work *os.Root, spec Spec, stdout, stderr io.Writer) (result Result) {
	result.ExitCode = -1
	if spec.Health != (Health{Kind: "none"}) {
		result.Err = ErrInvalid
		return
	}
	dir, binary, err := openProgram(ctx, work, spec)
	if err != nil {
		result.Err = err
		return
	}
	defer dir.Close()
	defer binary.Close()
	if spec.ExpectedExecutableSHA256 != "" {
		if err := verifyTaskExecutable(binary, spec.ExpectedExecutableSHA256); err != nil {
			result.Err = err
			return
		}
	}
	cmd := foregroundCommand(dir, binary, spec)
	var outputLock sync.Mutex
	for _, stream := range []struct {
		dest io.Writer
		fd   *io.Writer
	}{{stdout, &cmd.Stdout}, {stderr, &cmd.Stderr}} {
		if stream.dest == nil {
			continue
		}
		pipe, err := newTaskPipe(taskWriter{stream.dest, &outputLock})
		if err != nil {
			result.Err = ErrStart
			return
		}
		*stream.fd = pipe.write
		defer func() {
			if pipe.finish() != nil {
				result.Err = errors.Join(result.Err, ErrCleanup)
			}
		}()
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ctx.Err(); err != nil {
		result.Err = err
		return
	}
	if err := cmd.Start(); err != nil {
		result.Err = ErrStart
		return
	}
	exited := observeExit(cmd)
	var observed bool
	var observeErr error
	select {
	case observeErr = <-exited:
		observed = true
	case <-ctx.Done():
	}
	result.Err = ctx.Err()
	reapGroup(cmd, spec.StopTimeout, exited, observed, observeErr, &result)
	if result.ExitCode == -1 && result.Err == nil {
		result.Err = ErrSignaled
	}
	return
}

type taskPipe struct {
	read, write *os.File
	done        chan error
}

func newTaskPipe(dest io.Writer) (*taskPipe, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	p := &taskPipe{read: read, write: write, done: make(chan error, 1)}
	go func() {
		_, err := io.Copy(dest, read)
		read.Close()
		p.done <- err
	}()
	return p, nil
}

// Even after reaping the process group another holder of the write descriptor
// could prevent EOF. Return a cleanup error when the stream failed to drain.
func (p *taskPipe) finish() error {
	p.write.Close()
	timer := time.AfterFunc(time.Second, func() { p.read.Close() })
	err := <-p.done
	timer.Stop()
	return err
}

// The caller may use the same writer for both streams.
type taskWriter struct {
	dest io.Writer
	lock *sync.Mutex
}

func (w taskWriter) Write(b []byte) (int, error) {
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.dest.Write(b)
}
