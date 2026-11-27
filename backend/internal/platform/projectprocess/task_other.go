//go:build !linux && !windows

package projectprocess

import (
	"context"
	"io"
	"os"
)

func RunTask(context.Context, *os.Root, Spec, io.Writer, io.Writer) Result {
	return Result{ExitCode: -1, Err: ErrUnsupported}
}
