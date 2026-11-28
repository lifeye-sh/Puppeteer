//go:build windows

package agent

import (
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/wincontainer"
	"strconv"
)

func containerHost() (wincontainer.Host, error) {
	var h wincontainer.Host
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return h, e
	}
	defer k.Close()
	b, _, e := k.GetStringValue("CurrentBuildNumber")
	if e != nil {
		return h, e
	}
	h.Build, e = strconv.Atoi(b)
	if e != nil {
		return h, e
	}
	kind, _, e := k.GetStringValue("InstallationType")
	if e != nil {
		return h, e
	}
	switch kind {
	case "Server", "Server Core", "Nano Server":
		h.Server = true
	case "Client":
	default:
		return h, wincontainer.ErrInvalid
	}
	manager, err := mgr.Connect()
	if err == nil {
		defer manager.Disconnect()
		running := func(name string) bool {
			service, err := manager.OpenService(name)
			if err != nil {
				return false
			}
			defer service.Close()
			status, err := service.Query()
			return err == nil && status.State == svc.Running
		}
		h.HyperVReady = running("vmms") && running("vmcompute")
	}
	return h, nil
}
func lockContainerUnit(id string) (func(), error) {
	n, e := windows.UTF16PtrFromString(`Global\NextTerminalWindowsContainer-` + id)
	if e != nil {
		return nil, e
	}
	handle, e := windows.CreateMutex(nil, false, n)
	if e != nil && !errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		return nil, e
	}
	// The named mutex exists while the owning worker holds its handle.
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(handle)
		return nil, wincontainer.ErrInvalid
	}
	return func() { windows.CloseHandle(handle) }, nil
}
