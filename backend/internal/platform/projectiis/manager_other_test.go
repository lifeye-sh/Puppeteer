//go:build !windows

package projectiis

import (
	"context"
	"errors"
	"testing"
)

func TestIISUnsupported(t *testing.T) {
	ctx := context.Background()
	s := fixture()
	for _, fn := range []func(context.Context, Spec) (Result, error){Install, Inspect, Start, Stop} {
		if _, err := fn(ctx, s); !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
	}
	if _, err := Replace(ctx, s, s); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
