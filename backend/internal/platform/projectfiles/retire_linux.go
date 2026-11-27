//go:build linux

package projectfiles

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

// RetireCandidate completes a durable retirement intent in the enclosing job
// journal. The selector lock prevents a concurrent activation/rollback, and a
// checked rename keeps a partially removed tree out of the activation path.
func RetireCandidate(ctx context.Context, root *os.Root, owner ReleaseOwner, current, retired Receipt) error {
	if !owner.valid() || !current.valid() || !retired.valid() {
		return ErrInvalid
	}
	dir, e := lockRelease(ctx, root)
	if e != nil {
		return e
	}
	defer dir.Close()
	state, v, pending, e := loadRelease(root, owner)
	if e != nil {
		return e
	}
	if pending != nil || !sameReceipt(v.Current, &current) || sameReceipt(v.Current, &retired) || sameReceipt(v.Previous, &retired) {
		return ErrConflict
	}
	known := false
	for _, record := range state.Records {
		if record.Status == "applied" && sameReceipt(record.Request.Candidate, &retired) {
			known = true
			break
		}
	}
	if !known {
		return ErrConflict
	}
	stage, trash := retired.Candidate(), "retired-"+retired.AttemptID
	if _, e = root.Lstat(stage); e == nil {
		if _, e = Verify(ctx, root, retired); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = unix.Renameat2(int(dir.Fd()), stage, int(dir.Fd()), trash, unix.RENAME_NOREPLACE); e != nil {
			return e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = dir.Sync(); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = root.RemoveAll(trash); e != nil {
		return e
	}
	return dir.Sync()
}
