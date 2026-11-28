//go:build windows

package winprivate

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"unsafe"
)

const systemSID = "S-1-5-18"
const administratorsSID = "S-1-5-32-544"
const fileDeleteChild = 0x00000040 // FILE_DELETE_CHILD is not exported by x/sys/windows.

var ErrMachineIdentity = errors.New("machine credentials require LocalSystem or an elevated administrator")
var ErrServiceIdentity = errors.New("Windows Agent service requires LocalSystem")

// MachineStore is the credential profile shared by an elevated installer and
// LocalSystem. It never grants an individual installer account access and never
// enables privileges, changes identities, or repairs existing ACLs.
// This is not the executable-directory policy or an SCM installer.
type MachineStore struct{}

// OpenTree is for local elevated installation tools. Deployment execution must
// still use OpenMachineTree, whose LocalSystem-only identity check is unchanged.
func (MachineStore) OpenTree(root *os.Root) (*MachineTree, error) {
	sid, err := machinePrincipal()
	if err != nil {
		return nil, err
	}
	return openTree(root, sid)
}

// CheckInstallParent rejects a service directory whose parent can be renamed,
// deleted or have its ACL changed by an untrusted principal. Callers must use
// a direct drive child; nested ancestors need their own equivalent check.
func (MachineStore) CheckInstallParent(path string) error {
	sid, err := machinePrincipal()
	if err != nil {
		return err
	}
	path, err = localPath(path)
	if err != nil {
		return err
	}
	for _, c := range path[3:] {
		if c == '\\' {
			return ErrUnsafe
		}
	}
	parent, done, err := pinParent(path, sid, false)
	if err != nil {
		return err
	}
	defer done()
	sd, err := windows.GetSecurityInfo(parent, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return validateInstallParent(sd)
}

func validateInstallParent(sd *windows.SECURITY_DESCRIPTOR) error {
	trusted := func(s string) bool {
		return s == systemSID || s == administratorsSID || s == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" // TrustedInstaller
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trusted(owner.String()) {
		return ErrUnsafe
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return ErrUnsafe
	}
	for n := uint32(0); n < uint32(acl.AceCount); n++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, n, &ace); err != nil {
			return err
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceSize < 16 {
			return ErrUnsafe
		}
		principal := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !principal.IsValid() || int(ace.Header.AceSize) < 8+principal.Len() {
			return ErrUnsafe
		}
		if !trusted(principal.String()) && ace.Mask&(fileDeleteChild|windows.DELETE|windows.WRITE_DAC|windows.WRITE_OWNER|windows.GENERIC_ALL|windows.GENERIC_WRITE) != 0 {
			return ErrUnsafe
		}
	}
	return nil
}

func machinePrincipal() (string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	if user.User.Sid.String() == systemSID {
		return systemSID, nil
	}
	if !token.IsElevated() {
		return "", ErrMachineIdentity
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return "", err
	}
	if administratorOwner(groups.AllGroups()) {
		return administratorsSID, nil
	}
	return "", ErrMachineIdentity
}

func administratorOwner(groups []windows.SIDAndAttributes) bool {
	for _, g := range groups {
		if g.Sid != nil && g.Sid.String() == administratorsSID && g.Attributes&windows.SE_GROUP_ENABLED != 0 && g.Attributes&windows.SE_GROUP_OWNER != 0 && g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			return true
		}
	}
	return false
}

// RequireLocalSystem checks the process token, not an environment variable,
// account display name, group membership alone, or a caller supplied SID.
func RequireLocalSystem() error {
	sid, err := currentSID()
	if err != nil {
		return err
	}
	if sid != systemSID {
		return ErrServiceIdentity
	}
	return nil
}

func (MachineStore) CreateDirectory(path string) error {
	sid, err := machinePrincipal()
	if err != nil {
		return err
	}
	return createDirectoryWithSID(path, sid)
}
func (MachineStore) Read(path string) ([]byte, error) {
	sid, err := machinePrincipal()
	if err != nil {
		return nil, err
	}
	return readWithSID(path, sid)
}
func (MachineStore) Create(path string, raw []byte) error {
	sid, err := machinePrincipal()
	if err != nil {
		return err
	}
	return createWithSID(path, sid, raw)
}
func (MachineStore) Replace(path string, raw []byte) error {
	sid, err := machinePrincipal()
	if err != nil {
		return err
	}
	return replaceWithSID(path, sid, raw)
}
