//go:build !windows

package projectscm

import "context"

func ReservedSID(context.Context, Identity) (string, error) { return "", ErrUnsupported }
