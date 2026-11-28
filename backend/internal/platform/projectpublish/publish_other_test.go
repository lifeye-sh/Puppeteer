//go:build !linux

package projectpublish

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectfiles"
	"testing"
)

func TestUnsupportedPublication(t *testing.T) {
	ctx := context.Background()
	if _, err := Provision(ctx, nil, Binding{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := Publish(ctx, nil, nil, Binding{}, projectfiles.Receipt{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context, *os.Root, Receipt) error{Verify, Confirm} {
		if err := fn(ctx, nil, Receipt{}); !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
	}
}
