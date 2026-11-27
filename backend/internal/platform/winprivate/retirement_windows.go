//go:build windows

package winprivate

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// RemoveRetired removes only a child of an already verified private or unit
// directory. It opens and inspects every object's handle without traversing
// reparse points, and deletes that same handle. Partial deletion is resumable.
func (t *MachineTree) RemoveRetired(ctx context.Context, name string) error {
	if t == nil || t.file == nil {
		return ErrUnsafe
	}
	return removeRetired(ctx, t.file, name, func(h windows.Handle) error { return privateACL(h, t.sid) }, 0)
}
func (t *PublicationTree) RemoveRetired(ctx context.Context, name string) error {
	if t == nil || t.file == nil || t.base {
		return ErrUnsafe
	}
	return removeRetired(ctx, t.file, name, func(h windows.Handle) error { return publicationACL(h, t.owner, t.reader, false) }, 0)
}
func removeRetired(ctx context.Context, parent *os.File, name string, acl func(windows.Handle) error, depth int) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if !treeName(name) || depth > 36 {
		return ErrUnsafe
	}
	parentHandle := windows.Handle(parent.Fd())
	access := uint32(windows.FILE_GENERIC_READ | windows.READ_CONTROL | windows.DELETE)
	directory := true
	h, e := openAt(parentHandle, name, access, windows.FILE_OPEN, true, nil)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if errors.Is(e, windows.ERROR_DIRECTORY) {
		directory = false
		h, e = openAt(parentHandle, name, access, windows.FILE_OPEN, false, nil)
	}
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	f := os.NewFile(uintptr(h), name)
	defer f.Close()
	if _, e = inspect(h, directory); e != nil {
		return e
	}
	if e = acl(h); e != nil {
		return e
	}
	if directory {
		names, e := (&MachineTree{file: f}).Names(65536)
		if e != nil {
			return e
		}
		for _, child := range names {
			if e = removeRetired(ctx, f, child, acl, depth+1); e != nil {
				return e
			}
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = deleteHandle(h); e != nil {
		return e
	}
	return nil
}
