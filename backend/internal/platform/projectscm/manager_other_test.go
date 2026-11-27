//go:build !windows

package projectscm

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedSCM(t *testing.T) {
	ctx := context.Background()
	s := fixture()
	if _, err := Install(ctx, s); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := Replace(ctx, s, s); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context, Spec) (Snapshot, error){Inspect, Start, Stop} {
		if _, err := fn(ctx, s); !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
	}
}
