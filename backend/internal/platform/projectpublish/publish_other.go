//go:build !linux

package projectpublish

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectfiles"
)

func Provision(context.Context, *os.Root, Binding) (*os.Root, error) { return nil, ErrUnsupported }
func Publish(context.Context, *os.Root, *os.Root, Binding, projectfiles.Receipt) (Receipt, error) {
	return Receipt{}, ErrUnsupported
}
func Verify(context.Context, *os.Root, Receipt) error  { return ErrUnsupported }
func Confirm(context.Context, *os.Root, Receipt) error { return ErrUnsupported }
