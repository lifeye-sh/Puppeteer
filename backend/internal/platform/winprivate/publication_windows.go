//go:build windows

package winprivate

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const publicationReadMask = uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE)
const publicationTraverseMask = uint32(windows.FILE_TRAVERSE)
const authenticatedUsersSID = "S-1-5-11"

// PublicationTree is distinct from private credentials/candidates. Its base
// grants authenticated users traversal only; each unit grants one service or
// IIS pool SID read/execute. Applications never receive write/delete/ACL rights.
type PublicationTree struct {
	file          *os.File
	owner, reader string
	base          bool
}

func ValidApplicationSID(sid string) bool {
	parts := strings.Split(sid, "-")
	if len(parts) != 9 || parts[0] != "S" || parts[1] != "1" || parts[2] != "5" || parts[3] != "80" && parts[3] != "82" {
		return false
	}
	nonzero := false
	for _, part := range parts[4:] {
		n, e := strconv.ParseUint(part, 10, 32)
		if e != nil || strconv.FormatUint(n, 10) != part {
			return false
		}
		nonzero = nonzero || n != 0
	}
	return nonzero
}
func publicationDescriptor(owner, reader string, base bool) (*windows.SECURITY_DESCRIPTOR, error) {
	mask := publicationReadMask
	if base {
		if reader != authenticatedUsersSID {
			return nil, ErrUnsafe
		}
		mask = publicationTraverseMask
	} else if !ValidApplicationSID(reader) {
		return nil, ErrUnsafe
	}
	trusted := []string{owner}
	for _, sid := range []string{systemSID, administratorsSID} {
		if sid != owner {
			trusted = append(trusted, sid)
		}
	}
	sddl := "O:" + owner + "D:P"
	for _, sid := range trusted {
		sddl += "(A;;FA;;;" + sid + ")"
	}
	sddl += "(A;;0x" + strconv.FormatUint(uint64(mask), 16) + ";;;" + reader + ")"
	return windows.SecurityDescriptorFromString(sddl)
}
func validatePublicationDescriptor(sd *windows.SECURITY_DESCRIPTOR, owner, reader string, base bool) error {
	mask := publicationReadMask
	if base {
		if reader != authenticatedUsersSID {
			return ErrUnsafe
		}
		mask = publicationTraverseMask
	} else if !ValidApplicationSID(reader) {
		return ErrUnsafe
	}
	control, _, e := sd.Control()
	if e != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return ErrUnsafe
	}
	full := map[string]bool{owner: true, systemSID: true, administratorsSID: true}
	gotOwner, _, e := sd.Owner()
	if e != nil || gotOwner == nil || !full[gotOwner.String()] {
		return ErrUnsafe
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil || int(acl.AceCount) != len(full)+1 {
		return ErrUnsafe
	}
	seen := map[string]bool{}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 || ace.Header.AceSize < 16 {
			return ErrUnsafe
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || int(ace.Header.AceSize) < 8+sid.Len() {
			return ErrUnsafe
		}
		name := sid.String()
		if seen[name] {
			return ErrUnsafe
		}
		seen[name] = true
		if full[name] {
			if ace.Mask != 0x001f01ff {
				return ErrUnsafe
			}
		} else if name != reader || ace.Mask != windows.ACCESS_MASK(mask) {
			return ErrUnsafe
		}
	}
	return nil
}
func publicationACL(handle windows.Handle, owner, reader string, base bool) error {
	sd, e := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return e
	}
	return validatePublicationDescriptor(sd, owner, reader, base)
}
func createPublicationRoot(path, owner string) error {
	path, e := localPath(path)
	if e != nil {
		return e
	}
	parent, done, e := pinParent(path, owner, false, true)
	if e != nil {
		return e
	}
	defer done()
	sd, e := publicationDescriptor(owner, authenticatedUsersSID, true)
	if e != nil {
		return e
	}
	h, e := openAt(parent, filepath.Base(path), windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.READ_CONTROL, windows.FILE_CREATE, true, sd)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(h), path)
	defer file.Close()
	if _, e = inspect(h, true); e == nil {
		e = publicationACL(h, owner, authenticatedUsersSID, true)
	}
	if e != nil {
		return e
	}
	if e = file.Sync(); e == nil {
		e = windows.FlushFileBuffers(parent)
	}
	if e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}
func CreatePublicationRoot(path string) error {
	if e := RequireLocalSystem(); e != nil {
		return e
	}
	return createPublicationRoot(path, systemSID)
}
func openPublicationRoot(root *os.Root, owner string) (*PublicationTree, error) {
	tree, e := openTreeValidated(root, owner, func(h windows.Handle, sid string) error { return publicationACL(h, sid, authenticatedUsersSID, true) })
	if e != nil {
		return nil, e
	}
	return &PublicationTree{file: tree.file, owner: owner, reader: authenticatedUsersSID, base: true}, nil
}
func OpenPublicationRoot(root *os.Root) (*PublicationTree, error) {
	if e := RequireLocalSystem(); e != nil {
		return nil, e
	}
	return openPublicationRoot(root, systemSID)
}

// User publication profiles are for explicitly user-owned local tooling; they
// do not satisfy the production LocalSystem gate above.
func CreateUserPublicationRoot(path string) error {
	sid, e := currentSID()
	if e != nil {
		return e
	}
	return createPublicationRoot(path, sid)
}
func OpenUserPublicationRoot(root *os.Root) (*PublicationTree, error) {
	sid, e := currentSID()
	if e != nil {
		return nil, e
	}
	return openPublicationRoot(root, sid)
}
func (t *PublicationTree) Close() error { return t.file.Close() }
func (t *PublicationTree) Sync() error  { return t.file.Sync() }
func (t *PublicationTree) Name() string { return t.file.Name() }
func (t *PublicationTree) Names(limit int) ([]string, error) {
	return (&MachineTree{file: t.file}).Names(limit)
}
func (t *PublicationTree) directory(name, reader string, create, remove bool) (*PublicationTree, error) {
	if t == nil || t.file == nil || !treeName(name) || !ValidApplicationSID(reader) || !t.base && reader != t.reader {
		return nil, ErrUnsafe
	}
	access := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.READ_CONTROL)
	if remove {
		access |= windows.DELETE
	}
	disposition := uint32(windows.FILE_OPEN)
	var sd *windows.SECURITY_DESCRIPTOR
	var e error
	if create {
		disposition = windows.FILE_CREATE
		sd, e = publicationDescriptor(t.owner, reader, false)
		if e != nil {
			return nil, e
		}
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, access, disposition, true, sd)
	if e != nil {
		return nil, e
	}
	file := os.NewFile(uintptr(h), filepath.Join(t.file.Name(), name))
	if _, e = inspect(h, true); e == nil {
		e = publicationACL(h, t.owner, reader, false)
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
	return &PublicationTree{file: file, owner: t.owner, reader: reader}, nil
}
func (t *PublicationTree) OpenUnit(name, reader string) (*PublicationTree, error) {
	if !t.base {
		return nil, ErrUnsafe
	}
	return t.directory(name, reader, false, false)
}
func (t *PublicationTree) CreateUnit(name, reader string) (*PublicationTree, error) {
	if !t.base {
		return nil, ErrUnsafe
	}
	return t.directory(name, reader, true, false)
}
func (t *PublicationTree) OpenDirectory(name string) (*PublicationTree, error) {
	if t.base {
		return nil, ErrUnsafe
	}
	return t.directory(name, t.reader, false, false)
}
func (t *PublicationTree) CreateDirectory(name string) (*PublicationTree, error) {
	if t.base {
		return nil, ErrUnsafe
	}
	return t.directory(name, t.reader, true, false)
}
func (t *PublicationTree) CreateFile(name string, raw []byte) (err error) {
	if t == nil || t.file == nil || t.base || !treeName(name) || len(raw) > MaxTreeFileBytes {
		return ErrUnsafe
	}
	sd, e := publicationDescriptor(t.owner, t.reader, false)
	if e != nil {
		return e
	}
	h, e := openAt(windows.Handle(t.file.Fd()), name, windows.FILE_GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.DELETE, windows.FILE_CREATE, false, sd)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(h), name)
	defer func() { err = errors.Join(err, file.Close()) }()
	if _, e = inspect(h, false); e == nil {
		e = publicationACL(h, t.owner, t.reader, false)
	}
	if e == nil {
		var n int
		n, e = file.Write(raw)
		if e == nil && n != len(raw) {
			e = io.ErrShortWrite
		}
	}
	if e == nil {
		e = file.Sync()
	}
	if e != nil {
		return errors.Join(e, deleteHandle(h))
	}
	if e = t.Sync(); e != nil {
		return errors.Join(ErrTreeUncertain, e)
	}
	return nil
}
func (t *PublicationTree) ReadFile(name string, limit int64) ([]byte, error) {
	if t == nil || t.file == nil || t.base || !treeName(name) || limit < 1 || limit > MaxTreeFileBytes {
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
	if e = publicationACL(h, t.owner, t.reader, false); e != nil {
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
	if uint64(len(raw)) != size || int64(len(raw)) > limit {
		return nil, ErrUnsafe
	}
	return raw, nil
}
func (t *PublicationTree) RenameDirectory(from, to string) error {
	if t.base {
		return ErrUnsafe
	}
	return t.renameDirectory(from, to, t.reader)
}
func (t *PublicationTree) RenameUnit(from, to, reader string) error {
	if !t.base {
		return ErrUnsafe
	}
	return t.renameDirectory(from, to, reader)
}
func (t *PublicationTree) renameDirectory(from, to, reader string) error {
	if !treeName(from) || !treeName(to) || strings.EqualFold(from, to) {
		return ErrUnsafe
	}
	source, e := t.directory(from, reader, false, true)
	if e != nil {
		return e
	}
	defer source.Close()
	if e = renameTreeHandle(windows.Handle(source.file.Fd()), windows.Handle(t.file.Fd()), to); e != nil {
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
