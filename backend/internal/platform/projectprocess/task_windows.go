//go:build windows

package projectprocess

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"puppeteer/backend/internal/platform/winjob"
	"puppeteer/backend/internal/platform/winprivate"
)

func RunTask(ctx context.Context, root *os.Root, spec Spec, stdout, stderr io.Writer) Result {
	out := Result{ExitCode: -1}
	if root == nil || stdout == nil || stderr == nil || len(spec.Environment) != 0 || spec.PayloadExecutable != "" {
		out.Err = ErrInvalid
		return out
	}
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		out.Err = err
		return out
	}
	if spec.ExpectedExecutableSHA256 != "" {
		f, done, e := winprivate.PinRegisteredExecutable(spec.Executable)
		if e != nil {
			out.Err = e
			return out
		}
		defer done()
		if e = verifyTaskExecutable(f, spec.ExpectedExecutableSHA256); e != nil {
			out.Err = e
			return out
		}
	}
	p, err := winjob.StartTask(ctx, winjob.Spec{Executable: spec.Executable, Directory: root.Name(), Arguments: spec.Arguments, Environment: []string{"SystemRoot=" + win}, MaxProcesses: 32}, stdout, stderr)
	if err != nil {
		out.Err = err
		return out
	}
	r := p.Wait()
	if errors.Is(r.Err, winjob.ErrCleanup) || r.Err != nil {
		out.Err = errors.Join(ErrCleanup, r.Err)
		return out
	}
	if r.Cancelled {
		out.Err = ctx.Err()
		return out
	}
	out.ExitCode = int(r.ExitCode)
	return out
}
