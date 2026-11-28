//go:build !linux

package projectsystemd

import "context"

func SupportsStateDirectory(context.Context) error { return ErrUnsupported }

func CheckTarget(context.Context, Identity, *Receipt) error { return ErrUnsupported }

func Install(context.Context, Spec) (Receipt, error)              { return Receipt{}, ErrUnsupported }
func Replace(context.Context, Receipt, Spec) (Receipt, error)     { return Receipt{}, ErrUnsupported }
func Inspect(context.Context, Receipt) (Snapshot, error)          { return Snapshot{}, ErrUnsupported }
func Reload(context.Context, Receipt) (Snapshot, error)           { return Snapshot{}, ErrUnsupported }
func Start(context.Context, Receipt) (Snapshot, error)            { return Snapshot{}, ErrUnsupported }
func Stop(context.Context, Receipt) (Snapshot, error)             { return Snapshot{}, ErrUnsupported }
func SetEnabled(context.Context, Receipt, bool) (Snapshot, error) { return Snapshot{}, ErrUnsupported }
