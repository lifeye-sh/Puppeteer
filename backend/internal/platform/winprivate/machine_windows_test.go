//go:build windows

package winprivate

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

const testUserSID = "S-1-5-21-1000-2000-3000-1001"

func TestMachineDescriptors(t *testing.T) {
	for _, owner := range []string{systemSID, administratorsSID} {
		sd, err := descriptor(owner)
		if err != nil {
			t.Fatal(err)
		}
		for _, reader := range []string{systemSID, administratorsSID} {
			if err := validateDescriptor(sd, reader); err != nil {
				t.Fatal("installer/service descriptor mismatch", owner, reader, err)
			}
		}
		if err := validateDescriptor(sd, testUserSID); err == nil {
			t.Fatal("personal profile adopted machine descriptor")
		}
	}
	personal, err := descriptor(testUserSID)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateDescriptor(personal, testUserSID); err != nil {
		t.Fatal(err)
	}
	if err = validateDescriptor(personal, systemSID); err == nil {
		t.Fatal("installer's personal ACE accepted for machine profile")
	}
	for name, sddl := range map[string]string{
		"missing-system": "O:BAD:P(A;;FA;;;BA)",
		"missing-admin":  "O:SYD:P(A;;FA;;;SY)",
		"duplicate":      "O:SYD:P(A;;FA;;;SY)(A;;FA;;;SY)",
		"unprotected":    "O:SYD:(A;;FA;;;SY)(A;;FA;;;BA)",
		"inherited":      "O:SYD:P(A;OI;FA;;;SY)(A;;FA;;;BA)",
		"broad":          "O:SYD:P(A;;FA;;;SY)(A;;FA;;;WD)",
		"owner":          "O:" + testUserSID + "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
		"read-only":      "O:SYD:P(A;;FR;;;SY)(A;;FA;;;BA)",
		"deny":           "O:SYD:P(D;;FA;;;SY)(A;;FA;;;BA)",
		"null":           "O:SYD:NO_ACCESS_CONTROL",
		"empty":          "O:SYD:P",
	} {
		t.Run(name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(sddl)
			if err != nil {
				t.Fatal(err)
			}
			if err = validateDescriptor(sd, systemSID); err == nil {
				t.Fatal("unsafe machine descriptor accepted")
			}
		})
	}
}

func TestMachineIdentityRejection(t *testing.T) {
	if _, err := machinePrincipal(); err == nil {
		t.Skip("negative test requires a non-elevated process")
	}
	dir := privateDir(t)
	path := filepath.Join(dir, "agent.json")
	if err := Create(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	store := MachineStore{}
	if err := store.CreateDirectory(filepath.Join(dir, "machine")); !errors.Is(err, ErrMachineIdentity) {
		t.Fatal("directory identity gate", err)
	}
	if _, err := store.Read(path); !errors.Is(err, ErrMachineIdentity) {
		t.Fatal("read identity gate", err)
	}
	if err := store.Create(filepath.Join(dir, "new.json"), []byte("secret")); !errors.Is(err, ErrMachineIdentity) {
		t.Fatal("create identity gate", err)
	}
	if err := store.Replace(path, []byte("changed")); !errors.Is(err, ErrMachineIdentity) {
		t.Fatal("replace identity gate", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("identity gate modified directory", err)
	}
	raw, err := Read(path)
	if err != nil || string(raw) != "original" {
		t.Fatal("identity gate modified file", err)
	}
	if err = RequireLocalSystem(); !errors.Is(err, ErrServiceIdentity) {
		t.Fatal("service identity gate", err)
	}
}

func TestMachineFilesPrivileged(t *testing.T) {
	if _, err := machinePrincipal(); err != nil {
		t.Skip("requires an actual elevated administrator or LocalSystem token")
	}
	store := MachineStore{}
	dir := filepath.Join(t.TempDir(), "machine")
	if err := store.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDirectory(dir); err == nil {
		t.Fatal("existing directory adopted")
	}
	path := filepath.Join(dir, "agent.json")
	if err := store.Create(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(path, []byte("overwrite")); err == nil {
		t.Fatal("existing config overwritten")
	}
	if err := store.Replace(path, []byte("rotated")); err != nil {
		t.Fatal(err)
	}
	raw, err := store.Read(path)
	if err != nil || string(raw) != "rotated" {
		t.Fatal("machine persistence", err)
	}
	parent, done, err := pinParent(path, systemSID, true)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	h, err := openAt(parent, "agent.json", windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err = privateACL(h, administratorsSID); err != nil {
		t.Fatal("installer cannot validate rotated ACL", err)
	}
	if err = privateACL(h, systemSID); err != nil {
		t.Fatal("service cannot validate rotated ACL", err)
	}
	if RequireLocalSystem() != nil {
		if err = Replace(path, []byte("personal profile")); err == nil {
			t.Fatal("personal storage downgraded machine directory")
		}
	}
}

func TestAdministratorOwnerEligibility(t *testing.T) {
	admin, err := windows.StringToSid(administratorsSID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.StringToSid(testUserSID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		sid   *windows.SID
		flags uint32
		want  bool
	}{
		{"enabled-owner", admin, windows.SE_GROUP_ENABLED | windows.SE_GROUP_OWNER, true},
		{"disabled", admin, windows.SE_GROUP_OWNER, false},
		{"not-owner", admin, windows.SE_GROUP_ENABLED, false},
		{"deny-only", admin, windows.SE_GROUP_ENABLED | windows.SE_GROUP_OWNER | windows.SE_GROUP_USE_FOR_DENY_ONLY, false},
		{"other-group", user, windows.SE_GROUP_ENABLED | windows.SE_GROUP_OWNER, false},
		{"missing-sid", nil, windows.SE_GROUP_ENABLED | windows.SE_GROUP_OWNER, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := administratorOwner([]windows.SIDAndAttributes{{Sid: tt.sid, Attributes: tt.flags}}); got != tt.want {
				t.Fatal("incorrect administrator owner eligibility")
			}
		})
	}
}
