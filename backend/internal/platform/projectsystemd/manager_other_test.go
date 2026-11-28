//go:build !linux

package projectsystemd

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedManager(t *testing.T) {
	c := context.Background()
	if _, e := Install(c, fixtureSpec()); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	if _, e := Replace(c, Receipt{}, fixtureSpec()); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	for _, fn := range []func(context.Context, Receipt) (Snapshot, error){Inspect, Reload, Start, Stop} {
		if _, e := fn(c, Receipt{}); !errors.Is(e, ErrUnsupported) {
			t.Fatal(e)
		}
	}
	if _, e := SetEnabled(c, Receipt{}, true); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	if _, e := InitOperations(c, nil, Identity{}); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	if _, e := InspectOperations(c, nil, Identity{}); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	if _, e := ExecuteRecorded(c, nil, Identity{}, OperationRequest{}); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
}
