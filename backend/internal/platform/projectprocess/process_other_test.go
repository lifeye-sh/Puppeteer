//go:build !linux

package projectprocess

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

func TestUnsupportedDoesNotStart(t *testing.T) {
	if _, err := Start(context.Background(), nil, Spec{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	want := ErrUnsupported
	if runtime.GOOS == "windows" {
		want = ErrInvalid
	}
	if r := RunTask(context.Background(), nil, Spec{}, nil, nil); !errors.Is(r.Err, want) || r.ExitCode != -1 {
		t.Fatal(r)
	}
}
