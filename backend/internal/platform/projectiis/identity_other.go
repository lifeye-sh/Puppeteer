//go:build !windows

package projectiis

import "context"

func ApplicationSID(context.Context, Spec) (string, error) { return "", ErrUnsupported }
