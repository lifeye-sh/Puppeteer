//go:build !linux

package projectprocess

import (
	"context"

	"os"
)

func start(context.Context, *os.Root, Spec) (*Process, error) { return nil, ErrUnsupported }
