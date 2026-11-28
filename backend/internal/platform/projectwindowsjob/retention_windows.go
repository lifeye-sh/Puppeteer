//go:build windows

package projectwindowsjob

import (
	"bytes"
	"context"
	"encoding/json"
	"os"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/winprivate"
)

type windowsRetirement struct {
	root    *os.Root
	private *winprivate.MachineTree
	nativeDriver
}

func (d windowsRetirement) healthy(ctx context.Context, v Version) error {
	if e := d.Verify(ctx, v); e != nil {
		return e
	}
	state, e := projectscm.Inspect(ctx, v.Spec)
	if e != nil {
		return e
	}
	if state.State != "running" || state.ProcessID == 0 {
		return ErrConflict
	}
	return ctx.Err()
}
func (d windowsRetirement) verifyRetired(ctx context.Context, v Version) error {
	if e := d.Verify(ctx, v); e != nil {
		return e
	}
	_, e := projectfiles.Verify(ctx, d.root, v.Publication.Source)
	return e
}
func (d windowsRetirement) removeRetired(ctx context.Context, v Version) error {
	if e := v.validate(d.scope); e != nil {
		return e
	}
	p, e := os.OpenRoot(d.scope.PublicationRoot)
	if e != nil {
		return e
	}
	defer p.Close()
	base, e := winprivate.OpenPublicationRoot(p)
	if e != nil {
		return e
	}
	defer base.Close()
	unit, e := base.OpenUnit(d.scope.Binding.Directory(), d.scope.Binding.ReaderSID)
	if e != nil {
		return e
	}
	defer unit.Close()
	raw, e := unit.ReadFile(".binding.json", 4096)
	if e != nil {
		return e
	}
	want, _ := json.Marshal(d.scope.Binding)
	if !bytes.Equal(raw, want) {
		return ErrConflict
	}
	if e = unit.RemoveRetired(ctx, v.Publication.Directory()); e != nil {
		return e
	}
	if d.scope.NativeExecutable == "" {
		if e = unit.RemoveRetired(ctx, "wrapper-"+versionID(v)+".json"); e != nil {
			return e
		}
	}
	if e = unit.Sync(); e != nil {
		return e
	}
	if e = d.private.RemoveRetired(ctx, "stage-"+versionID(v)); e != nil {
		return e
	}
	return d.private.Sync()
}
