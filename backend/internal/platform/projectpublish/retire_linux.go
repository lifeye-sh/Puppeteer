//go:build linux

package projectpublish

import (
	"context"
	"os"
)

// RemoveRetired removes only a known release child of an exactly bound unit.
// The coordinator MUST verify the publication, protect active/rollback versions,
// and durably record retirement intent before calling this function. Missing or
// partially removed children are allowed so interrupted retirement is resumable.
func RemoveRetired(ctx context.Context, root *os.Root, r Receipt) error {
	if !r.valid() {
		return ErrInvalid
	}
	if e := checkCaller(ctx, r.Binding); e != nil {
		return e
	}
	dir, e := bindingRoot(root, r.Binding)
	if e != nil {
		return e
	}
	defer dir.Close()
	if e = lock(ctx, dir); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = root.RemoveAll(r.Directory()); e != nil {
		return e
	}
	return dir.Sync()
}
