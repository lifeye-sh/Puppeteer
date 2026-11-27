//go:build !linux && !windows

package projectfiles

import (
	"context"
	"os"
)

func Stage(context.Context, *os.Root, Input, []byte) (Receipt, error) {
	return Receipt{}, ErrUnsupported
}
func Verify(context.Context, *os.Root, Receipt) (Manifest, error) { return Manifest{}, ErrUnsupported }
