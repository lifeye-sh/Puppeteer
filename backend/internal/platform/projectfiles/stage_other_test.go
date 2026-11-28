//go:build !linux && !windows

package projectfiles

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedPlatformDoesNotStage(t *testing.T) {
	if _, err := Stage(context.Background(), nil, Input{}, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), nil, Receipt{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := InitRelease(context.Background(), nil, ReleaseOwner{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := InspectRelease(context.Background(), nil, ReleaseOwner{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := SwitchRelease(context.Background(), nil, SwitchRequest{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := ReconcileRelease(context.Background(), nil, ReleaseOwner{}, ""); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, _, err := OpenCurrent(context.Background(), nil, ReleaseOwner{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
