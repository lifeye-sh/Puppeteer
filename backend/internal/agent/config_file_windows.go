//go:build windows

package agent

import "puppeteer/backend/internal/platform/winprivate"

func saveConfigFile(path string, raw []byte) error {
	// The service shares the machine profile with its elevated installer. Never
	// fall back to the user profile after a machine ACL or write failure.
	if winprivate.RequireLocalSystem() == nil {
		return (winprivate.MachineStore{}).Replace(path, raw)
	}
	return winprivate.Replace(path, raw)
}
