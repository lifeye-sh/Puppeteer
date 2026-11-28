//go:build linux

package projectprocess

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTaskChild(t *testing.T) {
	switch os.Getenv("PDR_TEST_LOCAL_TASK") {
	case "print":
		if os.Getenv("PDR_TEST_MUST_NOT_INHERIT") != "" {
			os.Exit(200)
		}
		if err := os.WriteFile("summary", []byte("done"), 0600); err != nil {
			os.Exit(201)
		}
		io.WriteString(os.Stdout, strings.Repeat("o", 131072))
		io.WriteString(os.Stderr, "diagnostic")
		code, _ := strconv.Atoi(os.Getenv("PDR_TEST_CODE"))
		os.Exit(code)
	case "signal":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	case "wait":
		time.Sleep(30 * time.Second)
		os.Exit(202)
	case "wait-for-cancel":
		signal.Ignore(syscall.SIGTERM)
		if os.WriteFile("started", []byte("ready"), 0600) != nil {
			os.Exit(203)
		}
		time.Sleep(30 * time.Second)
		os.Exit(204)
	default:
		t.Skip("task child only")
	}
}

func TestTaskCancelRunningGroup(t *testing.T) {
	nonRoot(t)
	work := privatePayload(t)
	spec := taskSpec(t, "wait-for-cancel")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	finished := make(chan Result, 1)
	go func() { finished <- RunTask(ctx, work, spec, nil, nil) }()
	for {
		if _, err := work.Stat("started"); err == nil {
			break
		}
		select {
		case r := <-finished:
			t.Fatal("task exited before cancellation", r)
		case <-ctx.Done():
			t.Fatal("task did not start", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	r := <-finished
	if !errors.Is(r.Err, context.Canceled) || r.ExitCode != -1 || !r.Forced {
		t.Fatal(r)
	}
}

func TestTaskNormalExitWithOutputError(t *testing.T) {
	nonRoot(t)
	work := privatePayload(t)
	stream, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	stream.Close()
	spec := taskSpec(t, "print")
	spec.Environment = append(spec.Environment, "PDR_TEST_CODE=17")
	r := RunTask(t.Context(), work, spec, io.Discard, stream)
	if r.ExitCode != 17 || !errors.Is(r.Err, ErrCleanup) {
		t.Fatal("output failure lost when child exited normally", r)
	}
}

func taskSpec(t *testing.T, mode string) Spec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{Executable: exe, Arguments: []string{"-test.run=^TestTaskChild$"},
		Environment: []string{"PDR_TEST_LOCAL_TASK=" + mode}, Health: Health{Kind: "none"},
		StartTimeout: time.Second, StopTimeout: 100 * time.Millisecond}
}

func TestTaskShortLivedOutputAndExitCodes(t *testing.T) {
	nonRoot(t)
	t.Setenv("PDR_TEST_MUST_NOT_INHERIT", "set")
	for _, code := range []int{0, 3, 255} {
		work := privatePayload(t)
		spec := taskSpec(t, "print")
		spec.Environment = append(spec.Environment, "PDR_TEST_CODE="+strconv.Itoa(code))
		var stdout, stderr bytes.Buffer
		r := RunTask(t.Context(), work, spec, &stdout, &stderr)
		if r.Err != nil || r.ExitCode != code || stdout.String() != strings.Repeat("o", 131072) || stderr.String() != "diagnostic" {
			t.Fatal(r, stdout.Len(), stderr.Len())
		}
		if raw, err := work.ReadFile("summary"); err != nil || string(raw) != "done" {
			t.Fatal("wrong working directory", err)
		}
	}
}

func TestTaskCancellationDeadlineAndSignal(t *testing.T) {
	nonRoot(t)
	work := privatePayload(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := RunTask(ctx, work, taskSpec(t, "print"), nil, nil); !errors.Is(r.Err, context.Canceled) || r.ExitCode != -1 {
		t.Fatal(r)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if r := RunTask(ctx, work, taskSpec(t, "wait"), nil, nil); !errors.Is(r.Err, context.DeadlineExceeded) || r.ExitCode != -1 {
		t.Fatal(r)
	}
	if r := RunTask(t.Context(), work, taskSpec(t, "signal"), nil, nil); !errors.Is(r.Err, ErrSignaled) || r.ExitCode != -1 {
		t.Fatal(r)
	}
}

func TestTaskOutputWithHeldDescriptor(t *testing.T) {
	p, err := newTaskPipe(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	held, err := unix.Dup(int(p.write.Fd()))
	if err != nil {
		p.finish()
		t.Fatal(err)
	}
	defer unix.Close(held)
	finished := make(chan error, 1)
	go func() { finished <- p.finish() }()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("unclosed output stream reported successful EOF")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("output collection did not release the held stream")
	}
}
