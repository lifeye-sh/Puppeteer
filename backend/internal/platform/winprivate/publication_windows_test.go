//go:build windows

package winprivate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const testApplicationSID = "S-1-5-80-123-456-789-100-200"
const otherApplicationSID = "S-1-5-82-123-456-789-100-201"

func restrictedAccess(t *testing.T, sd *windows.SECURITY_DESCRIPTOR, restriction string, desired uint32) bool {
	t.Helper()
	sid, e := windows.StringToSid(restriction)
	if e != nil {
		t.Fatal(e)
	}
	var original windows.Token
	if e = windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &original); e != nil {
		t.Fatal(e)
	}
	defer original.Close()
	entry := windows.SIDAndAttributes{Sid: sid}
	var restricted windows.Token
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	// DISABLE_MAX_PRIVILEGE only removes privileges; no AppLocker bypass flag.
	ok, _, callErr := proc.Call(uintptr(original), 1, 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&entry)), uintptr(unsafe.Pointer(&restricted)))
	runtime.KeepAlive(entry)
	if ok == 0 {
		t.Fatal(callErr)
	}
	defer restricted.Close()
	var token windows.Token
	if e = windows.DuplicateTokenEx(restricted, windows.TOKEN_QUERY, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &token); e != nil {
		t.Fatal(e)
	}
	defer token.Close()
	mapping := struct{ Read, Write, Execute, All uint32 }{windows.FILE_GENERIC_READ, windows.FILE_GENERIC_WRITE, windows.FILE_GENERIC_EXECUTE, 0x001f01ff}
	var privileges [1024]uint32
	length := uint32(unsafe.Sizeof(privileges))
	var granted uint32
	var allowed int32
	check := windows.NewLazySystemDLL("advapi32.dll").NewProc("AccessCheck")
	ok, _, callErr = check.Call(uintptr(unsafe.Pointer(sd)), uintptr(token), uintptr(desired), uintptr(unsafe.Pointer(&mapping)), uintptr(unsafe.Pointer(&privileges)), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&granted)), uintptr(unsafe.Pointer(&allowed)))
	runtime.KeepAlive(sd)
	if ok == 0 {
		t.Fatal(callErr)
	}
	return allowed != 0 && granted&desired == desired
}
func publicationFixture(t *testing.T) (*PublicationTree, string) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "publications")
	if e := CreateUserPublicationRoot(name); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	tree, e := OpenUserPublicationRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { tree.Close() })
	if e = RequireLocalSystem(); e != nil {
		if p, e := OpenPublicationRoot(root); !errors.Is(e, ErrServiceIdentity) {
			if p != nil {
				p.Close()
			}
			t.Fatal("machine gate bypass", e)
		}
	}
	return tree, name
}
func TestPublicationApplicationAccessBoundaries(t *testing.T) {
	tree, _ := publicationFixture(t)
	unit, e := tree.CreateUnit("unit-one", testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	unit.Close()
	unit, e = tree.OpenUnit("unit-one", testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	defer unit.Close()
	version, e := unit.CreateDirectory("pending-version")
	if e != nil {
		t.Fatal(e)
	}
	if e = version.CreateFile("app.exe", []byte("immutable application")); e != nil {
		t.Fatal(e)
	}
	version.Close()
	if e = unit.RenameDirectory("pending-version", "release-version"); e != nil {
		t.Fatal(e)
	}
	version, e = unit.OpenDirectory("release-version")
	if e != nil {
		t.Fatal(e)
	}
	defer version.Close()
	raw, e := version.ReadFile("app.exe", 100)
	if e != nil || string(raw) != "immutable application" {
		t.Fatal(string(raw), e)
	}
	if e = version.CreateFile("app.exe", []byte("replace")); e == nil {
		t.Fatal("immutable file replaced")
	}
	if wrong, e := tree.OpenUnit("unit-one", otherApplicationSID); e == nil {
		wrong.Close()
		t.Fatal("wrong application SID accepted")
	}
	sd, e := windows.GetSecurityInfo(windows.Handle(version.file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		t.Fatal(e)
	}
	if !restrictedAccess(t, sd, testApplicationSID, publicationReadMask) {
		t.Fatal("application cannot read/execute")
	}
	for _, access := range []uint32{windows.FILE_WRITE_DATA, windows.FILE_APPEND_DATA, windows.DELETE, windows.WRITE_DAC, windows.WRITE_OWNER, 0x40 /* FILE_DELETE_CHILD */} {
		if restrictedAccess(t, sd, testApplicationSID, access) {
			t.Fatalf("application can mutate: %x", access)
		}
	}
	if restrictedAccess(t, sd, otherApplicationSID, publicationReadMask) {
		t.Fatal("another unit can read")
	}
	baseSD, e := windows.GetSecurityInfo(windows.Handle(tree.file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		t.Fatal(e)
	}
	if !restrictedAccess(t, baseSD, authenticatedUsersSID, windows.FILE_TRAVERSE) || restrictedAccess(t, baseSD, authenticatedUsersSID, windows.FILE_LIST_DIRECTORY) {
		t.Fatal("base grants more than traversal")
	}
}
func TestPublicationRejectsWeakDescriptorsAndAliases(t *testing.T) {
	owner, e := currentSID()
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"S-1-1-0", "S-1-5-19", "S-1-5-20", "S-1-5-32-544", "S-1-5-80-0-0-0-0-0", "S-1-5-80-01-2-3-4-5", "S-1-5-80-4294967296-2-3-4-5"} {
		if ValidApplicationSID(bad) {
			t.Fatal("broad/invalid identity", bad)
		}
	}
	sd, e := publicationDescriptor(owner, testApplicationSID, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = validatePublicationDescriptor(sd, owner, testApplicationSID, false); e != nil {
		t.Fatal(e)
	}
	text := sd.String()
	for _, bad := range []string{strings.ReplaceAll(text, "0x1200a9", "FA"), strings.ReplaceAll(text, "D:P", "D:"), strings.ReplaceAll(text, testApplicationSID, otherApplicationSID)} {
		if bad == text {
			continue
		}
		changed, e := windows.SecurityDescriptorFromString(bad)
		if e != nil {
			t.Fatal(e)
		}
		if validatePublicationDescriptor(changed, owner, testApplicationSID, false) == nil {
			t.Fatal("weak descriptor accepted", bad)
		}
	}
	tree, name := publicationFixture(t)
	unit, e := tree.CreateUnit("unit-one", testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	if e = unit.CreateFile("app.exe", []byte("original")); e != nil {
		t.Fatal(e)
	}
	unit.Close()
	if e = os.Link(filepath.Join(name, "unit-one", "app.exe"), filepath.Join(name, "unit-one", "alias.exe")); e != nil {
		t.Fatal(e)
	}
	unit, e = tree.OpenUnit("unit-one", testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	defer unit.Close()
	if _, e = unit.ReadFile("app.exe", 100); e == nil {
		t.Fatal("hardlink accepted")
	}
}
