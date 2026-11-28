//go:build windows

package agent

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

func provisionWindowsUnit(ctx context.Context, u WindowsServiceUnit, wrapper []byte) error {
	if err := winprivate.RequireLocalSystem(); err != nil {
		return err
	}
	public, err := os.OpenRoot(u.Scope.PublicationRoot)
	if err != nil {
		return err
	}
	defer public.Close()
	// Check both directory profiles before initializing the private journal.
	publication, err := winprivate.OpenPublicationRoot(public)
	if err != nil {
		return err
	}
	defer publication.Close()
	private, err := os.OpenRoot(u.Root)
	if err != nil {
		return err
	}
	defer private.Close()
	tree, err := winprivate.OpenMachineTree(private)
	if err != nil {
		return err
	}
	defer tree.Close()
	view, err := projectwindowsjob.Init(ctx, private, u.Scope)
	if err != nil {
		return err
	}
	if len(view.Records) != 0 {
		return errors.New("local provisioning is limited to units without service executions")
	}
	lock, err := tree.Lock(ctx, "execution.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = projectpublish.InitWindows(ctx, public, u.Scope.Binding); err != nil {
		return err
	}
	if u.Scope.NativeExecutable != "" {
		return ctx.Err()
	}
	path, err := projectwrapper.EnsureExecutable(ctx, public, u.Scope.Binding, wrapper, u.Scope.WrapperSHA256)
	if err != nil {
		return err
	}
	if path != u.Scope.WrapperExecutable {
		return projectwindowsjob.ErrConflict
	}
	return ctx.Err()
}
