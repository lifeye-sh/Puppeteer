//go:build windows

// Package winprivate stores Agent credentials in a local, protected directory.
// It never repairs an existing ACL or follows reparse points. This is a storage
// primitive, not permission to enable the Windows service or updater.
package winprivate

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const MaxBytes = 16 * 1024

var ErrUnsafe = errors.New("private file requires a protected local directory, trusted owner and private ACL")

func localPath(path string) (string, error) {
	path = strings.ReplaceAll(path, "/", `\`)
	if len(path) < 4 || len(path) > 240 || path[1] != ':' || path[2] != '\\' || !((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) {
		return "", ErrUnsafe
	}
	for _, part := range strings.Split(path[3:], `\`) {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsAny(part, `<>:"|?*`) {
			return "", ErrUnsafe
		}
		for _, r := range part {
			if r < 32 || r == 127 {
				return "", ErrUnsafe
			}
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" {
			return "", ErrUnsafe
		}
		runes := []rune(base)
		if len(runes) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && strings.ContainsRune("0123456789¹²³", runes[3]) {
			return "", ErrUnsafe
		}
	}
	return filepath.Clean(path), nil
}

func currentSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

func descriptor(sid string) (*windows.SECURITY_DESCRIPTOR, error) {
	principals := []string{sid}
	for _, p := range []string{"S-1-5-18", "S-1-5-32-544"} {
		if p != sid {
			principals = append(principals, p)
		}
	}
	sddl := "O:" + sid + "D:P"
	for _, p := range principals {
		sddl += "(A;;FA;;;" + p + ")"
	}
	return windows.SecurityDescriptorFromString(sddl)
}

func privateACL(h windows.Handle, sid string) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return validateDescriptor(sd, sid)
}

func validateDescriptor(sd *windows.SECURITY_DESCRIPTOR, sid string) error {
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return ErrUnsafe
	}
	required := map[string]bool{sid: false, systemSID: false, administratorsSID: false}
	trusted := func(v string) bool { _, ok := required[v]; return ok }
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trusted(owner.String()) {
		return ErrUnsafe
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || int(acl.AceCount) != len(required) {
		return ErrUnsafe
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		// Only ordinary, explicit full-control ACEs for trusted principals. Deny,
		// object, callback and inherited ACEs are rejected rather than guessed.
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 || ace.Header.AceSize < 16 || ace.Mask != 0x001f01ff {
			return ErrUnsafe
		}
		p := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !p.IsValid() || int(ace.Header.AceSize) < 8+p.Len() || !trusted(p.String()) || required[p.String()] {
			return ErrUnsafe
		}
		required[p.String()] = true
	}
	return nil
}

func inspect(h windows.Handle, directory bool) (windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	kind, err := windows.GetFileType(h)
	if err != nil {
		return info, err
	}
	if kind != windows.FILE_TYPE_DISK {
		return info, ErrUnsafe
	}
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return info, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || (!directory && info.NumberOfLinks != 1) {
		return info, ErrUnsafe
	}
	return info, nil
}

// openAt resolves exactly one validated component under an already verified
// directory handle. Ancestor renames cannot redirect it to a different tree.
func openAt(parent windows.Handle, name string, access, disposition uint32, directory bool, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return windows.InvalidHandle, ErrUnsafe
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	oa.Length = uint32(unsafe.Sizeof(oa))
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if directory {
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	share := uint32(windows.FILE_SHARE_READ)
	if directory {
		share |= windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	}
	if disposition == windows.FILE_CREATE {
		share = 0
		if !directory {
			options |= windows.FILE_WRITE_THROUGH
		}
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &oa, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, share, disposition, options, 0, 0)
	if err != nil {
		return windows.InvalidHandle, fmt.Errorf("open private path component: %w", ntError(err))
	}
	return h, nil
}

func ntError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		return status.Errno()
	}
	return err
}

// Keep a handle to each checked ancestor, and resolve every child relative to
// that handle. Sharing flags alone do not prevent directory renames on Windows.
func pinParent(path, sid string, requirePrivate bool, writable ...bool) (windows.Handle, func(), error) {
	parent := filepath.Dir(path)
	root, _ := windows.UTF16PtrFromString(parent[:3])
	if windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return windows.InvalidHandle, nil, ErrUnsafe
	}
	handles := []windows.Handle{}
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE | windows.READ_CONTROL)
	rootAccess := access
	if len(writable) > 0 && writable[0] && len(parent) == 3 {
		rootAccess |= windows.FILE_GENERIC_WRITE
	}
	h, err := windows.CreateFile(root, rootAccess, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return windows.InvalidHandle, nil, err
	}
	handles = append(handles, h)
	if _, err = inspect(h, true); err != nil {
		closeAll()
		return windows.InvalidHandle, nil, err
	}
	if len(parent) > 3 {
		parts := strings.Split(parent[3:], `\`)
		for i, part := range parts {
			partAccess := access
			if len(writable) > 0 && writable[0] && i == len(parts)-1 {
				partAccess |= windows.FILE_GENERIC_WRITE
			}
			h, err = openAt(h, part, partAccess, windows.FILE_OPEN, true, nil)
			if err != nil {
				closeAll()
				return windows.InvalidHandle, nil, err
			}
			handles = append(handles, h)
			if _, err = inspect(h, true); err != nil {
				closeAll()
				return windows.InvalidHandle, nil, err
			}
		}
	}
	if requirePrivate {
		if err = privateACL(h, sid); err != nil {
			closeAll()
			return windows.InvalidHandle, nil, err
		}
	}
	return h, closeAll, nil
}

// Delete only the created object by handle, never by a potentially renamed path.
func deleteHandle(h windows.Handle) error {
	value := byte(1)
	return ntError(windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, &value, 1, windows.FileDispositionInformation))
}

// CreateDirectory creates exactly one new directory with its private ACL from
// the outset. Existing directories are never adopted or chmod'ed.
func CreateDirectory(path string) error {
	sid, err := currentSID()
	if err != nil {
		return err
	}
	return createDirectoryWithSID(path, sid)
}

func createDirectoryWithSID(path, sid string) error {
	path, err := localPath(path)
	if err != nil {
		return err
	}
	parent, done, err := pinParent(path, sid, false)
	if err != nil {
		return err
	}
	defer done()
	sd, err := descriptor(sid)
	if err != nil {
		return err
	}
	h, err := openAt(parent, filepath.Base(path), windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.DELETE, windows.FILE_CREATE, true, sd)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if _, err = inspect(h, true); err == nil {
		err = privateACL(h, sid)
	}
	if err != nil {
		return errors.Join(err, deleteHandle(h))
	}
	return nil
}

func Read(path string) ([]byte, error) {
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	return readWithSID(path, sid)
}

func readWithSID(path, sid string) ([]byte, error) {
	path, err := localPath(path)
	if err != nil {
		return nil, err
	}
	parent, done, err := pinParent(path, sid, true)
	if err != nil {
		return nil, err
	}
	defer done()
	return readAt(parent, filepath.Base(path), sid)
}

func readAt(parent windows.Handle, name, sid string) ([]byte, error) {
	h, err := openAt(parent, name, windows.FILE_GENERIC_READ|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), name)
	defer f.Close()
	info, err := inspect(h, false)
	if err != nil {
		return nil, err
	}
	if err = privateACL(h, sid); err != nil {
		return nil, err
	}
	if uint64(info.FileSizeHigh)<<32|uint64(info.FileSizeLow) > MaxBytes {
		return nil, ErrUnsafe
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxBytes {
		return nil, ErrUnsafe
	}
	return raw, nil
}

// Return the same flushed handle for publication or cleanup; never reopen a
// temporary file by absolute path after checking its parent.
func writeNew(parent windows.Handle, name, sid string, raw []byte) (*os.File, error) {
	sd, err := descriptor(sid)
	if err != nil {
		return nil, err
	}
	h, err := openAt(parent, name, windows.FILE_GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.DELETE, windows.FILE_CREATE, false, sd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), name)
	if _, err = inspect(h, false); err == nil {
		err = privateACL(h, sid)
	}
	if err == nil {
		var n int
		n, err = f.Write(raw)
		if err == nil && n != len(raw) {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		cleanup := deleteHandle(h)
		closeErr := f.Close()
		return nil, fmt.Errorf("validate/write created credential: %w", errors.Join(err, cleanup, closeErr))
	}
	return f, nil
}

func Create(path string, raw []byte) error {
	sid, err := currentSID()
	if err != nil {
		return err
	}
	return createWithSID(path, sid, raw)
}

func createWithSID(path, sid string, raw []byte) error {
	if len(raw) > MaxBytes {
		return ErrUnsafe
	}
	path, err := localPath(path)
	if err != nil {
		return err
	}
	parent, done, err := pinParent(path, sid, true)
	if err != nil {
		return err
	}
	defer done()
	f, err := writeNew(parent, filepath.Base(path), sid, raw)
	if err != nil {
		return err
	}
	return f.Close()
}

// Replace publishes a flushed, private sibling by handle within the verified
// parent. A sharing violation or unsafe target fails without truncating it.
func Replace(path string, raw []byte) error {
	sid, err := currentSID()
	if err != nil {
		return err
	}
	return replaceWithSID(path, sid, raw)
}

func replaceWithSID(path, sid string, raw []byte) error {
	if len(raw) > MaxBytes {
		return ErrUnsafe
	}
	path, err := localPath(path)
	if err != nil {
		return err
	}
	parent, done, err := pinParent(path, sid, true)
	if err != nil {
		return err
	}
	defer done()
	return replaceAt(parent, filepath.Base(path), sid, raw)
}

func replaceAt(parent windows.Handle, name, sid string, raw []byte) error {
	h, err := openAt(parent, name, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
	if err == nil {
		_, err = inspect(h, false)
		if err == nil {
			err = privateACL(h, sid)
		}
		windows.CloseHandle(h)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".agent-config-" + hex.EncodeToString(nonce[:]) + ".tmp"
	f, err := writeNew(parent, tmp, sid, raw)
	if err != nil {
		return err
	}
	if err = renameAt(windows.Handle(f.Fd()), parent, name); err != nil {
		cleanup := deleteHandle(windows.Handle(f.Fd()))
		closeErr := f.Close()
		return errors.Join(err, cleanup, closeErr)
	}
	return f.Close()
}

func renameAt(h, parent windows.Handle, name string) error {
	// Native alignment matches FILE_RENAME_INFORMATION on amd64 and arm64.
	info := struct {
		Replace byte
		Root    windows.Handle
		Length  uint32
		Name    [260]uint16
	}{Replace: 1, Root: parent}
	chars, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	if len(chars) > len(info.Name) {
		return ErrUnsafe
	}
	copy(info.Name[:], chars)
	info.Length = uint32((len(chars) - 1) * 2)
	size := uint32(unsafe.Offsetof(info.Name)) + info.Length
	// Deliberately use ordinary rename, without POSIX replacement of open files.
	return ntError(windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation))
}
