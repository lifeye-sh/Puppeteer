//go:build windows

package projectfiles

import (
	"context"
	"errors"
	"os"

	"puppeteer/backend/internal/platform/winprivate"
)

type windowsCandidateTree struct{ *winprivate.MachineTree }

func (t windowsCandidateTree) OpenDirectory(name string) (candidateTree, error) {
	child, e := t.MachineTree.OpenDirectory(name)
	if e != nil {
		return nil, e
	}
	return windowsCandidateTree{child}, nil
}
func (t windowsCandidateTree) CreateDirectory(name string) (candidateTree, error) {
	child, e := t.MachineTree.CreateDirectory(name)
	if e != nil {
		return nil, e
	}
	return windowsCandidateTree{child}, nil
}
func (t windowsCandidateTree) RenameDirectory(from, to string) error {
	e := t.MachineTree.RenameDirectory(from, to)
	if errors.Is(e, winprivate.ErrTreeUncertain) {
		return errors.Join(ErrUncertain, e)
	}
	return e
}

// Stage requires LocalSystem and an NTFS private machine tree. Interrupted
// pending directories remain isolated for explicit reconciliation. Windows
// application publication and activation require separate ownership checks.
func Stage(ctx context.Context, root *os.Root, in Input, data []byte) (Receipt, error) {
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return Receipt{}, e
	}
	defer tree.Close()
	r, e := stageTree(ctx, windowsCandidateTree{tree}, in, data)
	if errors.Is(e, winprivate.ErrTreeUncertain) {
		e = errors.Join(ErrUncertain, e)
	}
	return r, e
}
func Verify(ctx context.Context, root *os.Root, r Receipt) (Manifest, error) {
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return Manifest{}, e
	}
	defer tree.Close()
	return verifyTree(ctx, windowsCandidateTree{tree}, r)
}
