//go:build windows

package projectiis

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestIISNonSystemRefusal(t *testing.T) {
	if winprivate.RequireLocalSystem() == nil {
		t.Skip("requires a non-System caller")
	}
	ctx := context.Background()
	s := fixture()
	if _, err := ApplicationSID(ctx, s); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context, Spec) (Result, error){Install, Inspect, Start, Stop} {
		if _, err := fn(ctx, s); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
	if _, err := Replace(ctx, s, s); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}
