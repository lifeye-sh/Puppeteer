// Package projectprocess owns short-lived, foreground Linux application
// processes. It is an internal primitive, not a service manager or sandbox.
package projectprocess

import (
	"context"
	"errors"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrInvalid     = errors.New("invalid application process configuration")
	ErrUnsupported = errors.New("application process supervision requires Linux")
	ErrPrivilege   = errors.New("application process requires a non-root identity")
	ErrStart       = errors.New("application process could not start")
	ErrExited      = errors.New("application process exited")
	ErrSignaled    = errors.New("task process terminated by signal")
	ErrHealth      = errors.New("application health check failed")
	ErrCleanup     = errors.New("application process cleanup failed")
)

type Spec struct {
	// Exactly one: an absolute trusted runtime, or a native ELF inside payload.
	Executable               string
	PayloadExecutable        string
	ExpectedExecutableSHA256 string
	Arguments                []string
	// Complete environment; nothing is inherited from the runner.
	Environment  []string
	StartTimeout time.Duration
	StopTimeout  time.Duration
	Health       Health
}

type Result struct {
	Ready    bool
	Forced   bool
	ExitCode int
	Err      error
}

// Process owns only its newly created child/group. No PID can be supplied by a
// caller or restored from disk. Stop and Wait are safe for concurrent callers.
type Process struct {
	cancel context.CancelFunc
	done   chan struct{}
	result Result // written once before done closes
}

func (p *Process) Wait() Result { <-p.done; return p.result }
func (p *Process) Stop() Result { p.cancel(); return p.Wait() }

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validRelative(p string) bool {
	return p != "" && p != "." && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "../") && p != ".." && path.Clean(p) == p && !strings.ContainsAny(p, "\\\x00")
}

func (s Spec) validProgram() bool {
	if (s.Executable == "") == (s.PayloadExecutable == "") || s.StartTimeout < time.Millisecond || s.StartTimeout > time.Hour || s.StopTimeout < time.Millisecond || s.StopTimeout > 10*time.Minute || len(s.Arguments) > 64 || len(s.Environment) > 128 {
		return false
	}
	if s.Executable != "" && (!strings.HasPrefix(s.Executable, "/") || path.Clean(s.Executable) != s.Executable || s.Executable == "/" || strings.ContainsRune(s.Executable, 0)) || s.PayloadExecutable != "" && !validRelative(s.PayloadExecutable) {
		return false
	}
	total := len(s.Executable) + len(s.PayloadExecutable)
	seen := map[string]bool{}
	for _, value := range append(append([]string{}, s.Arguments...), s.Environment...) {
		total += len(value)
		if len(value) > 8192 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return false
		}
	}
	for _, entry := range s.Environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !envName.MatchString(key) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return total <= 65536
}

// Start verifies configuration and starts from a caller-verified payload root.
// It returns only after readiness, or after cleaning a failed startup. The
// lifetime context continues to own the returned process. The caller must Stop
// or cancel it, then Wait before releasing an execution reservation.
func Start(ctx context.Context, payload *os.Root, spec Spec) (*Process, error) {
	spec.Arguments = append([]string{}, spec.Arguments...)
	spec.Environment = append([]string{}, spec.Environment...)
	return start(ctx, payload, spec)
}
