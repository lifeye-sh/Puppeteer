//go:build !windows

package projectiis

import "context"

func execute(context.Context, string, Spec, *Spec) (Result, error) { return Result{}, ErrUnsupported }
