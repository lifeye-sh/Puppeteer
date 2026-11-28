//go:build windows

package winprivate

import (
	"golang.org/x/sys/windows"
	"os"
	"strings"
)

// RequireApplicationIdentity accepts the actual low-privilege service account
// with its enabled unit SID, or the exact IIS virtual account. It never changes
// tokens or accepts a caller-supplied identity as authentication.
func RequireApplicationIdentity(readerSID string) error {
	if !ValidApplicationSID(readerSID) {
		return ErrUnsafe
	}
	token := windows.GetCurrentProcessToken()
	user, e := token.GetTokenUser()
	if e != nil {
		return e
	}
	actual := user.User.Sid.String()
	if strings.HasPrefix(readerSID, "S-1-5-82-") && actual == readerSID {
		if token.IsElevated() {
			return ErrServiceIdentity
		}
		return nil
	}
	if actual != "S-1-5-19" && actual != "S-1-5-20" {
		return ErrServiceIdentity
	}
	groups, e := token.GetTokenGroups()
	if e != nil {
		return e
	}
	// A service logon can have a full, unsplit UAC token under LocalService.
	// Evaluate the effective groups of that exact service principal. A token
	// with administrator membership must never host an application.
	bound := false
	for _, g := range groups.AllGroups() {
		if g.Sid == nil || g.Attributes&windows.SE_GROUP_ENABLED == 0 || g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 {
			continue
		}
		switch g.Sid.String() {
		case administratorsSID:
			return ErrServiceIdentity
		case readerSID:
			bound = true
		}
	}
	if !bound {
		return ErrServiceIdentity
	}
	return nil
}

// OpenApplicationFile lets a nonprivileged wrapper pin an immutable published
// file. The returned handle denies write/delete sharing until closed. The caller
// must additionally verify its expected digest and keep executable handles open
// through process creation. It does not grant access to Agent credentials.
func OpenApplicationFile(path, readerSID string) (*os.File, error) {
	if e := RequireApplicationIdentity(readerSID); e != nil {
		return nil, e
	}
	return openApplicationFile(path, systemSID, readerSID)
}
func openApplicationFile(path, owner, reader string) (*os.File, error) {
	return openApplicationObject(path, owner, reader, false)
}
func OpenApplicationDirectory(path, readerSID string) (*os.File, error) {
	if e := RequireApplicationIdentity(readerSID); e != nil {
		return nil, e
	}
	return openApplicationObject(path, systemSID, readerSID, true)
}
func openApplicationObject(path, owner, reader string, directory bool) (*os.File, error) {
	path, e := localPath(path)
	if e != nil || !ValidApplicationSID(reader) {
		return nil, ErrUnsafe
	}
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_SEQUENTIAL_SCAN)
	if directory {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	share := uint32(windows.FILE_SHARE_READ)
	if directory {
		// The pinned directory cannot be renamed or deleted. Trusted publishers
		// need write-share to open this unit for the next version; the DACL still
		// grants the application only read and traverse.
		share |= windows.FILE_SHARE_WRITE
	}
	h, e := windows.CreateFile(name, windows.FILE_GENERIC_READ, share, nil, windows.OPEN_EXISTING, flags, 0)
	if e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), path)
	if _, e = inspect(h, directory); e == nil {
		e = publicationACL(h, owner, reader, false)
	}
	if e == nil {
		var resolved [1024]uint16
		n, err := windows.GetFinalPathNameByHandle(h, &resolved[0], uint32(len(resolved)), 0)
		if err != nil {
			e = err
		} else if n == 0 || n >= uint32(len(resolved)) {
			e = ErrUnsafe
		} else {
			final := windows.UTF16ToString(resolved[:n])
			final = strings.TrimPrefix(final, `\\?\`)
			if !strings.EqualFold(final, path) {
				e = ErrUnsafe
			}
		}
	}
	if e != nil {
		file.Close()
		return nil, e
	}
	return file, nil
}
