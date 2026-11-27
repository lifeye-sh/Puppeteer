//go:build windows

package projectwindowsjob

import (
	"context"
	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectscm"
	"strings"
)

// ReserveScope is a local, read-only provisioning helper. No remote caller may
// choose the local publication root, trusted wrapper hash, account or service SID.
func ReserveScope(ctx context.Context, owner projectfilejob.Owner, name, root, wrapperHash, account string) (Scope, error) {
	s := Scope{Owner: owner, Name: name, PublicationRoot: root, WrapperSHA256: wrapperHash, Account: account}
	s.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: owner.ProjectID, UnitID: owner.UnitID}}
	s.WrapperExecutable = root + `\` + s.Binding.Directory() + `\nt-app-runner.exe`
	sid, e := projectscm.ReservedSID(ctx, s.readerIdentity())
	if e != nil {
		return Scope{}, e
	}
	s.Binding.ReaderSID = sid
	if e = s.Validate(); e != nil {
		return Scope{}, e
	}
	return s, nil
}

func verifyReservedScope(ctx context.Context, s Scope) error {
	if e := s.Validate(); e != nil {
		return e
	}
	if s.NativeExecutable != "" {
		dir, e := windows.GetSystemDirectory()
		if e != nil {
			return e
		}
		if !strings.EqualFold(dir, s.NativeWorkingDirectory) {
			return ErrConflict
		}
	}
	sid, e := projectscm.ReservedSID(ctx, s.readerIdentity())
	if e != nil {
		return e
	}
	if sid != s.Binding.ReaderSID {
		return ErrConflict
	}
	return nil
}
