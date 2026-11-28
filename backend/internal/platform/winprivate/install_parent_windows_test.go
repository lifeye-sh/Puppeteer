//go:build windows

package winprivate

import (
	"golang.org/x/sys/windows"
	"testing"
)

func TestMachineInstallParent(t *testing.T) {
	for name, tc := range map[string]struct {
		sddl  string
		valid bool
	}{
		"system":          {"O:SYD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)", true},
		"inherited-only":  {"O:BAD:(A;;FA;;;BA)(A;OICIIO;FA;;;BU)(A;;FR;;;BU)", true},
		"child-creation":  {"O:BAD:(A;;FA;;;BA)(A;;0x00000006;;;AU)", true},
		"delete-child":    {"O:SYD:(A;;FA;;;SY)(A;;0x00000040;;;BU)", false},
		"write-acl":       {"O:SYD:(A;;FA;;;SY)(A;;WD;;;BU)", false},
		"untrusted-owner": {"O:BUD:(A;;FA;;;SY)", false},
		"generic-write":   {"O:SYD:(A;;FA;;;SY)(A;;GW;;;AU)", false},
	} {
		t.Run(name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			if err = validateInstallParent(sd); (err == nil) != tc.valid {
				t.Fatal(tc.valid, err)
			}
		})
	}
}
