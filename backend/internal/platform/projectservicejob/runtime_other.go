//go:build !linux

package projectservicejob

import (
	"context"
	"os"
)

func Runtime(context.Context, *os.Root, Scope, Request) (RuntimeReceipt, error) {
	return RuntimeReceipt{}, ErrUnsupported
}
