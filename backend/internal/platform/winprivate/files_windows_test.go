//go:build windows

package winprivate

import (
	"bytes"
	"encoding/binary"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func privateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "私有配置 with spaces")
	if err := CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPrivateFilesLifecycle(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "agent.json")
	if err := CreateDirectory(dir); err == nil {
		t.Fatal("existing directory adopted")
	}
	if err := Create(path, []byte("first-secret")); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, []byte("overwrite")); err == nil {
		t.Fatal("existing file overwritten")
	}
	raw, err := Read(path)
	if err != nil || string(raw) != "first-secret" {
		t.Fatal("read", err)
	}
	if err = Replace(path, []byte("rotated-secret")); err != nil {
		t.Fatal(err)
	}
	raw, err = Read(path)
	if err != nil || string(raw) != "rotated-secret" {
		t.Fatal("rotation", err)
	}
	if err = Replace(filepath.Join(dir, "second.json"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("temporary file left", err)
	}
	// An active reader prevents replacement; original content survives.
	h, err := open(path, windows.GENERIC_READ|windows.READ_CONTROL)
	if err != nil {
		t.Fatal(err)
	}
	err = Replace(path, []byte("must not publish"))
	windows.CloseHandle(h)
	if err == nil {
		t.Fatal("replacement ignored reader sharing")
	}
	raw, err = Read(path)
	if err != nil || string(raw) != "rotated-secret" {
		t.Fatal("failed replace damaged original", err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("failed replace left temporary file", err)
	}
}

func setDACL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRejectUnsafeACLAndLinks(t *testing.T) {
	for _, kind := range []string{"broad-file", "null-dacl", "inherited-dacl", "broad-parent", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := privateDir(t)
			path := filepath.Join(dir, "agent.json")
			if err := Create(path, []byte("original")); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "broad-file":
				setDACL(t, path, "D:P(A;;FA;;;WD)")
			case "broad-parent":
				setDACL(t, dir, "D:P(A;;FA;;;WD)")
			case "null-dacl":
				if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
			case "inherited-dacl":
				sid, _ := currentSID()
				sd, _ := descriptor(sid)
				dacl, _, _ := sd.DACL()
				if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Read(path); err == nil {
				t.Fatal("unsafe read accepted")
			}
			if err := Replace(path, []byte("overwrite")); err == nil {
				t.Fatal("unsafe replacement accepted")
			}
			raw, err := os.ReadFile(path)
			if err != nil || string(raw) != "original" {
				t.Fatal("unsafe target changed", err)
			}
		})
	}
}

func TestRejectReparsePoint(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := CreateDirectory(target); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target, "agent.json")
	if err := Create(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("symlink privilege unavailable")
		}
		t.Fatal(err)
	}
	if _, err := Read(filepath.Join(link, "agent.json")); err == nil {
		t.Fatal("ancestor reparse accepted")
	}
	if err := Replace(filepath.Join(link, "agent.json"), []byte("overwrite")); err == nil {
		t.Fatal("ancestor reparse written")
	}
	leaf := filepath.Join(target, "alias.json")
	if err := os.Symlink(path, leaf); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(leaf); err == nil {
		t.Fatal("leaf reparse accepted")
	}
	if err := Replace(leaf, []byte("overwrite")); err == nil {
		t.Fatal("leaf reparse written")
	}
}

func TestBoundsAndPathValidation(t *testing.T) {
	for _, path := range []string{"agent.json", `\\server\share\file`, `\\?\C:\private\file`, `C:relative`, `C:\private\..\file`, `C:\private\file:secret`, `C:\private\file.`, `C:\private\CON.txt`, `C:\private\LPT²`, `C:\private\file `, `C:\private\\file`, "C:\\private\\bad\x00file"} {
		if _, err := localPath(path); err == nil {
			t.Fatal("ambiguous path accepted", path)
		}
	}
	dir := privateDir(t)
	path := filepath.Join(dir, "agent.json")
	if err := Create(path, bytes.Repeat([]byte("a"), MaxBytes)); err != nil {
		t.Fatal(err)
	}
	if raw, err := Read(path); err != nil || len(raw) != MaxBytes {
		t.Fatal("boundary read", err)
	}
	if err := Replace(path, bytes.Repeat([]byte("b"), MaxBytes+1)); err == nil {
		t.Fatal("oversize write accepted")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("x")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Read(path); err == nil {
		t.Fatal("oversize read accepted")
	}
	ordinary := filepath.Join(t.TempDir(), "unsafe.json")
	if err = Create(ordinary, []byte(strings.Repeat("x", 2))); err == nil {
		t.Fatal("unprotected parent adopted")
	}
}

// Junction creation does not require the symlink privilege.
func TestRejectDirectoryJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := CreateDirectory(target); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target, "agent.json")
	if err := Create(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "junction")
	createJunctionFixture(t, link, target)
	defer os.Remove(link)
	if _, err := Read(filepath.Join(link, "agent.json")); err == nil {
		t.Fatal("junction ancestor accepted")
	}
	if err := Replace(filepath.Join(link, "agent.json"), []byte("overwrite")); err == nil {
		t.Fatal("junction ancestor written")
	}
	if err := CreateDirectory(filepath.Join(link, "child")); err == nil {
		t.Fatal("directory created through junction")
	}
	if _, err := Read(link); err == nil {
		t.Fatal("junction leaf accepted")
	}
	raw, err := Read(path)
	if err != nil || string(raw) != "original" {
		t.Fatal("junction target changed", err)
	}
}

// Build the mount-point fixture directly, without a shell or its policy/profile.
// Both paths belong to this test's fresh temporary directory.
func createJunctionFixture(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Mkdir(link, 0700); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	substitute, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		t.Fatal(err)
	}
	printName, err := windows.UTF16FromString(target)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 16+2*(len(substitute)+len(printName)))
	binary.LittleEndian.PutUint32(data[0:4], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(data[4:6], uint16(len(data)-8))
	binary.LittleEndian.PutUint16(data[10:12], uint16(2*(len(substitute)-1)))
	binary.LittleEndian.PutUint16(data[12:14], uint16(2*len(substitute)))
	binary.LittleEndian.PutUint16(data[14:16], uint16(2*(len(printName)-1)))
	for i, v := range append(substitute, printName...) {
		binary.LittleEndian.PutUint16(data[16+i*2:18+i*2], v)
	}
	var returned uint32
	if err = windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		t.Fatal("junction fixture", err)
	}
}

func TestParentRenameCannotRedirectIO(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "agent.json")
	if err := Create(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	parent, done, err := pinParent(path, sid, true)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	moved := dir + "-moved"
	if err = os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err = CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if err = Create(path, []byte("decoy")); err != nil {
		t.Fatal(err)
	}
	raw, err := readAt(parent, "agent.json", sid)
	if err != nil || string(raw) != "original" {
		t.Fatal("read redirected", err)
	}
	if err = replaceAt(parent, "agent.json", sid, []byte("rotated")); err != nil {
		t.Fatal(err)
	}
	f, err := writeNew(parent, "new.json", sid, []byte("new secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err = Read(path)
	if err != nil || string(raw) != "decoy" {
		t.Fatal("replacement redirected", err)
	}
	raw, err = Read(filepath.Join(moved, "agent.json"))
	if err != nil || string(raw) != "rotated" {
		t.Fatal("original directory not updated", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "new.json")); !os.IsNotExist(err) {
		t.Fatal("creation redirected", err)
	}
	raw, err = Read(filepath.Join(moved, "new.json"))
	if err != nil || string(raw) != "new secret" {
		t.Fatal("created file missing", err)
	}
}

func open(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}
