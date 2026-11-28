package projectwindowsjob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"

	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

// DiagnosticClass keeps paths, credentials, program arguments and remote
// response bodies out of logs while preserving native failure codes.
func DiagnosticClass(err error) string {
	if err == nil {
		return "ok"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("os_%d", uint64(errno))
	}
	for _, item := range []struct {
		err  error
		code string
	}{
		{context.Canceled, "cancelled"}, {context.DeadlineExceeded, "deadline"},
		{projectrunner.ErrExpired, "lease_expired"}, {projectrunner.ErrDenied, "scope_denied"},
		{fault.Denied, "denied"}, {fault.Conflict, "conflict"}, {ErrInvalid, "invalid"},
		{ErrConflict, "binding_changed"}, {ErrUnknown, "unknown"}, {io.EOF, "eof"},
	} {
		if errors.Is(err, item.err) {
			return item.code
		}
	}
	return fmt.Sprintf("%T", err)
}
