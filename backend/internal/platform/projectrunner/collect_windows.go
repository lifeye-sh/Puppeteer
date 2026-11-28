package projectrunner

import (
	"golang.org/x/sys/windows"
	"path/filepath"
)

func collectHost() (ProbeEvidence, error) {
	e := ProbeEvidence{Platform: LocalPlatform(), ServiceManager: "unavailable"}
	// SC_MANAGER_CONNECT only; never request service creation/change privileges.
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err == nil {
		windows.CloseServiceHandle(h)
		e.ServiceManager = "scm"
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return ProbeEvidence{}, err
	}
	present := false
	for _, name := range []string{"WebAdministration", "IISAdministration"} {
		found, e := directoryPresent(filepath.Join(dir, "WindowsPowerShell", "v1.0", "Modules", name))
		if e != nil {
			return ProbeEvidence{}, e
		}
		present = present || found
	}
	e.IISModulePresent = &present
	return e, nil
}
