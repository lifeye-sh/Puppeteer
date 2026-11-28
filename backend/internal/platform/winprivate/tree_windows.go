//go:build windows

package winprivate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"
)

// Lock serializes cooperating processes through a private, empty file whose
// open handle denies other writers and deletion. Windows releases the handle
// on process death; no stale PID file or force-unlock path is needed.
func (t *MachineTree) Lock(ctx context.Context, name string) (*os.File, error) {
	if t == nil || t.file == nil || !treeName(name) {
		return nil, ErrUnsafe
	}
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		h, e := openAt(windows.Handle(t.file.Fd()), name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
		var file *os.File
		if errors.Is(e, os.ErrNotExist) {
			file, e = writeNew(windows.Handle(t.file.Fd()), name, t.sid, nil)
			if e == nil {
				h = windows.Handle(file.Fd())
			}
		} else if e == nil {
			file = os.NewFile(uintptr(h), name)
		}
		if e == nil {
			info, check := inspect(h, false)
			if check == nil {
				check = privateACL(h, t.sid)
			}
			if check == nil && (info.FileSizeHigh != 0 || info.FileSizeLow != 0) {
				check = ErrUnsafe
			}
			if check == nil {
				check = t.Sync()
			}
			if check != nil {
				file.Close()
				return nil, check
			}
			return file, nil
		}
		if !errors.Is(e, windows.ERROR_SHARING_VIOLATION) && !errors.Is(e, os.ErrExist) {
			return nil, e
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// RemoveFile removes only the verified private single-link object opened under
// this parent. It never follows a caller-supplied absolute path.
func (t *MachineTree) RemoveFile(name string) error {
	if t == nil || t.file == nil || !treeName(name) {
		return ErrUnsafe
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.DELETE, windows.FILE_OPEN, false, nil)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(h), name)
	if _, e = inspect(h, false); e == nil {
		e = privateACL(h, t.sid)
	}
	if e != nil {
		file.Close()
		return e
	}
	e = deleteHandle(h)
	closeErr := file.Close()
	if e != nil {
		return e
	}
	if e = errors.Join(closeErr, t.Sync()); e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}

func (t *MachineTree) SyncFile(name string) error {
	if t == nil || t.file == nil || !treeName(name) {
		return ErrUnsafe
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(h), name)
	defer file.Close()
	if _, e = inspect(h, false); e == nil {
		e = privateACL(h, t.sid)
	}
	if e != nil {
		return e
	}
	return file.Sync()
}

// CreateAtomicFile exposes either a complete flushed file or no destination.
// Existing metadata is never replaced. A flush failure after rename is unknown.
func (t *MachineTree) CreateAtomicFile(name string, raw []byte) error {
	if t == nil || t.file == nil || !treeName(name) || len(raw) > 16<<20 {
		return ErrUnsafe
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return e
	}
	tmp := ".metadata-" + hex.EncodeToString(nonce[:]) + ".tmp"
	file, e := writeNew(windows.Handle(t.file.Fd()), tmp, t.sid, raw)
	if e != nil {
		return e
	}
	defer file.Close()
	if e = renameTreeHandle(windows.Handle(file.Fd()), windows.Handle(t.file.Fd()), name); e != nil {
		return errors.Join(e, deleteHandle(windows.Handle(file.Fd())))
	}
	if e = t.Sync(); e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}

func renameTreeHandle(source, parent windows.Handle, to string) error {
	info := struct {
		Replace byte
		Root    windows.Handle
		Length  uint32
		Name    [260]uint16
	}{Root: parent}
	chars, e := windows.UTF16FromString(to)
	if e != nil || len(chars) > len(info.Name) {
		return ErrUnsafe
	}
	copy(info.Name[:], chars)
	info.Length = uint32((len(chars) - 1) * 2)
	return ntError(windows.NtSetInformationFile(source, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Offsetof(info.Name))+info.Length, windows.FileRenameInformation))
}

// PinnedRoot bridges to os.Root only after verifying that its newly opened
// directory is the same NTFS object as this already trusted handle.
func (t *MachineTree) PinnedRoot() (*os.Root, error) {
	if t == nil || t.file == nil {
		return nil, ErrUnsafe
	}
	before, e := inspect(windows.Handle(t.file.Fd()), true)
	if e != nil {
		return nil, e
	}
	root, e := os.OpenRoot(t.file.Name())
	if e != nil {
		return nil, e
	}
	file, e := root.Open(".")
	if e != nil {
		root.Close()
		return nil, e
	}
	after, e := inspect(windows.Handle(file.Fd()), true)
	if e == nil {
		e = privateACL(windows.Handle(file.Fd()), t.sid)
	}
	file.Close()
	if e == nil && (before.VolumeSerialNumber != after.VolumeSerialNumber || before.FileIndexHigh != after.FileIndexHigh || before.FileIndexLow != after.FileIndexLow) {
		e = ErrUnsafe
	}
	if e != nil {
		root.Close()
		return nil, e
	}
	return root, nil
}

const MaxTreeFileBytes = 128 << 20

var ErrTreeUncertain = errors.New("private tree mutation requires durability reconciliation")

// MachineTree is a handle-anchored NTFS directory for release staging and
// journals. Only LocalSystem may open the production profile. It does not
// authorize a deployment or grant an application access to private payloads.
type MachineTree struct {
	file    *os.File
	sid     string
	namesMu sync.Mutex
}

func treeName(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, `\/`) {
		return false
	}
	_, e := localPath(`C:\` + name)
	return e == nil
}
func OpenMachineTree(root *os.Root) (*MachineTree, error) {
	if e := RequireLocalSystem(); e != nil {
		return nil, e
	}
	return openTree(root, systemSID)
}

// OpenUserTree uses the current account's private ACL profile, like Create and
// Replace. It is suitable for user-owned local storage and tooling. Agent
// deployment entry points must use OpenMachineTree instead.
func OpenUserTree(root *os.Root) (*MachineTree, error) {
	sid, e := currentSID()
	if e != nil {
		return nil, e
	}
	return openTree(root, sid)
}
func openTree(root *os.Root, sid string) (*MachineTree, error) {
	return openTreeValidated(root, sid, privateACL)
}
func openTreeValidated(root *os.Root, sid string, validate func(windows.Handle, string) error) (*MachineTree, error) {
	if root == nil {
		return nil, ErrUnsafe
	}
	path, e := localPath(root.Name())
	if e != nil {
		return nil, e
	}
	original, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer original.Close()
	before, e := inspect(windows.Handle(original.Fd()), true)
	if e != nil {
		return nil, e
	}
	parent, done, e := pinParent(path, sid, false)
	if e != nil {
		return nil, e
	}
	defer done()
	// os.OpenRoot deliberately does not share DELETE on its root handle. The
	// tree root is never renamed or deleted, so do not request DELETE here.
	h, e := openAt(parent, filepath.Base(path), windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.READ_CONTROL, windows.FILE_OPEN, true, nil)
	if e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), path)
	after, e := inspect(h, true)
	if e == nil && (before.VolumeSerialNumber != after.VolumeSerialNumber || before.FileIndexHigh != after.FileIndexHigh || before.FileIndexLow != after.FileIndexLow) {
		e = ErrUnsafe
	}
	if e == nil {
		e = validate(h, sid)
	}
	var filesystem [32]uint16
	if e == nil {
		e = windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &filesystem[0], uint32(len(filesystem)))
	}
	if e == nil && windows.UTF16ToString(filesystem[:]) != "NTFS" {
		e = ErrUnsafe
	}
	// Refuse this target before writing if its directory handles cannot be
	// flushed. Never silently substitute a weaker durability contract.
	if e == nil {
		e = file.Sync()
	}
	if e != nil {
		file.Close()
		return nil, e
	}
	return &MachineTree{file: file, sid: sid}, nil
}
func (t *MachineTree) Close() error {
	if t == nil || t.file == nil {
		return ErrUnsafe
	}
	return t.file.Close()
}
func (t *MachineTree) Sync() error {
	if t == nil || t.file == nil {
		return ErrUnsafe
	}
	return t.file.Sync()
}
func (t *MachineTree) openDirectory(name string, create bool, remove ...bool) (*MachineTree, error) {
	if t == nil || t.file == nil || !treeName(name) {
		return nil, ErrUnsafe
	}
	disposition := uint32(windows.FILE_OPEN)
	var sd *windows.SECURITY_DESCRIPTOR
	var e error
	if create {
		disposition = windows.FILE_CREATE
		sd, e = descriptor(t.sid)
		if e != nil {
			return nil, e
		}
	}
	access := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.READ_CONTROL)
	if len(remove) > 0 && remove[0] {
		access |= windows.DELETE
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, access, disposition, true, sd)
	if e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), filepath.Join(t.file.Name(), name))
	if _, e = inspect(h, true); e == nil {
		e = privateACL(h, t.sid)
	}
	if e != nil {
		file.Close()
		return nil, e
	}
	if create {
		if e = file.Sync(); e == nil {
			e = t.Sync()
		}
		if e != nil {
			file.Close()
			return nil, errors.Join(ErrTreeUncertain, e)
		}
	}
	return &MachineTree{file: file, sid: t.sid}, nil
}
func (t *MachineTree) OpenDirectory(name string) (*MachineTree, error) {
	return t.openDirectory(name, false)
}
func (t *MachineTree) CreateDirectory(name string) (*MachineTree, error) {
	return t.openDirectory(name, true)
}

func (t *MachineTree) CreateFile(name string, raw []byte) error {
	if t == nil || t.file == nil || !treeName(name) || len(raw) > MaxTreeFileBytes {
		return ErrUnsafe
	}
	file, e := writeNew(windows.Handle(t.file.Fd()), name, t.sid, raw)
	if e != nil {
		return e
	}
	e = file.Close()
	if e == nil {
		e = t.Sync()
	}
	if e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}
func (t *MachineTree) ReadFile(name string, limit int64) ([]byte, error) {
	if t == nil || t.file == nil || !treeName(name) || limit < 1 || limit > MaxTreeFileBytes {
		return nil, ErrUnsafe
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, windows.FILE_GENERIC_READ|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
	if e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), name)
	defer file.Close()
	info, e := inspect(h, false)
	if e != nil {
		return nil, e
	}
	if e = privateACL(h, t.sid); e != nil {
		return nil, e
	}
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	if size > uint64(limit) {
		return nil, ErrUnsafe
	}
	raw, e := io.ReadAll(io.LimitReader(file, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) > limit || uint64(len(raw)) != size {
		return nil, ErrUnsafe
	}
	return raw, nil
}

// ReplaceFile is for bounded private metadata, not application payload updates.
func (t *MachineTree) ReplaceFile(name string, raw []byte) error {
	if t == nil || t.file == nil || !treeName(name) || len(raw) > 16<<20 {
		return ErrUnsafe
	}
	if e := replaceAt(windows.Handle(t.file.Fd()), name, t.sid, raw); e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	if e := t.Sync(); e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}

// Names uses a fresh Go directory cursor over a duplicate of this verified
// handle. Go 1.27 enumerates with GetFileInformationByHandleEx, not a path glob.
func (t *MachineTree) Names(limit int) ([]string, error) {
	if t == nil || t.file == nil || limit < 1 || limit > 65536 {
		return nil, ErrUnsafe
	}
	t.namesMu.Lock()
	defer t.namesMu.Unlock()
	var h windows.Handle
	process := windows.CurrentProcess()
	if e := windows.DuplicateHandle(process, windows.Handle(t.file.Fd()), process, &h, 0, false, windows.DUPLICATE_SAME_ACCESS); e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), t.file.Name())
	defer file.Close()
	names, e := file.Readdirnames(limit + 1)
	if e != nil && !errors.Is(e, io.EOF) {
		return nil, e
	}
	if len(names) > limit {
		return nil, ErrUnsafe
	}
	for _, name := range names {
		if !treeName(name) {
			return nil, ErrUnsafe
		}
	}
	return names, nil
}
func (t *MachineTree) RenameDirectory(from, to string) error {
	if t == nil || t.file == nil || !treeName(from) || !treeName(to) || strings.EqualFold(from, to) {
		return ErrUnsafe
	}
	source, e := t.openDirectory(from, false, true)
	if e != nil {
		return e
	}
	defer source.Close()
	// FILE_RENAME_INFORMATION with ReplaceIfExists=false, rooted at the same
	// parent handle. No path reopening, POSIX overwrite, or copy/delete fallback.
	info := struct {
		Replace byte
		Root    windows.Handle
		Length  uint32
		Name    [260]uint16
	}{Root: windows.Handle(t.file.Fd())}
	chars, e := windows.UTF16FromString(to)
	if e != nil || len(chars) > len(info.Name) {
		return ErrUnsafe
	}
	copy(info.Name[:], chars)
	info.Length = uint32((len(chars) - 1) * 2)
	size := uint32(unsafe.Offsetof(info.Name)) + info.Length
	if e = ntError(windows.NtSetInformationFile(windows.Handle(source.file.Fd()), &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation)); e != nil {
		return e
	}
	if e = source.Sync(); e == nil {
		e = t.Sync()
	}
	if e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}
