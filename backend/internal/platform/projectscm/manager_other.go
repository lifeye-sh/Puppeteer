//go:build !windows

package projectscm

import "context"

func ApplicationSID(context.Context, Spec) (string, error) { return "", ErrUnsupported }

func Install(context.Context, Spec) (Receipt, error)       { return Receipt{}, ErrUnsupported }
func Replace(context.Context, Spec, Spec) (Receipt, error) { return Receipt{}, ErrUnsupported }
func Inspect(context.Context, Spec) (Snapshot, error)      { return Snapshot{}, ErrUnsupported }
func Start(context.Context, Spec) (Snapshot, error)        { return Snapshot{}, ErrUnsupported }
func Stop(context.Context, Spec) (Snapshot, error)         { return Snapshot{}, ErrUnsupported }
