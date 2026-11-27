//go:build windows

package projectscm

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/winprivate"
)

type manager struct {
	scm   *mgr.Mgr
	mutex windows.Handle
}

// ApplicationSID only resolves an installed service matching the owned definition.
func ApplicationSID(ctx context.Context, s Spec) (string, error) {
	d, e := Render(s)
	if e != nil {
		return "", e
	}
	m, e := openManager(ctx, s.Identity)
	if e != nil {
		return "", e
	}
	defer m.close()
	service, e := m.owned(d)
	if e != nil {
		return "", e
	}
	defer service.Close()
	sid, domain, _, e := windows.LookupSID("", `NT SERVICE\`+s.Identity.ServiceName())
	if e != nil {
		return "", e
	}
	if !strings.EqualFold(domain, "NT SERVICE") || !winprivate.ValidApplicationSID(sid.String()) || !strings.HasPrefix(sid.String(), "S-1-5-80-") {
		return "", ErrConflict
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	return sid.String(), nil
}

func (m *manager) close() {
	m.scm.Disconnect()
	windows.ReleaseMutex(m.mutex)
	windows.CloseHandle(m.mutex)
	runtime.UnlockOSThread()
}
func openManager(ctx context.Context, id Identity) (*manager, error) {
	if !id.valid() {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if winprivate.RequireLocalSystem() != nil {
		return nil, ErrDenied
	}
	// Win32 mutex ownership is thread-local, not goroutine-local.
	runtime.LockOSThread()
	retainThread := false
	defer func() {
		if !retainThread {
			runtime.UnlockOSThread()
		}
	}()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)")
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(`Global\NextTerminal-PDR-` + id.UnitID)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateMutex(&sa, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	locked := false
	defer func() {
		if !locked {
			windows.CloseHandle(handle)
		}
	}()
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		state, e := windows.WaitForSingleObject(handle, 50)
		if e != nil {
			return nil, e
		}
		switch state {
		case windows.WAIT_OBJECT_0:
			locked = true
		case windows.WAIT_ABANDONED:
			windows.ReleaseMutex(handle)
			return nil, ErrUncertain
		case uint32(windows.WAIT_TIMEOUT):
			continue
		default:
			return nil, ErrUncertain
		}
		break
	}
	scm, err := mgr.Connect()
	if err != nil {
		windows.ReleaseMutex(handle)
		windows.CloseHandle(handle)
		return nil, err
	}
	retainThread = true
	return &manager{scm, handle}, nil
}
func config(d Definition) mgr.Config {
	start := uint32(mgr.StartManual)
	if d.Spec.StartMode != "manual" {
		start = mgr.StartAutomatic
	}
	return mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: start, ErrorControl: mgr.ErrorNormal,
		BinaryPathName: d.CommandLine, ServiceStartName: `NT AUTHORITY\` + d.Spec.Account, DisplayName: d.Spec.DisplayName,
		Description: d.Description, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED, DelayedAutoStart: d.Spec.StartMode == "delayed-auto"}
}
func sameConfig(got, want mgr.Config) bool {
	return got.ServiceType == want.ServiceType && got.StartType == want.StartType && got.ErrorControl == want.ErrorControl &&
		got.BinaryPathName == want.BinaryPathName && strings.EqualFold(got.ServiceStartName, want.ServiceStartName) &&
		got.DisplayName == want.DisplayName && got.Description == want.Description && got.SidType == want.SidType &&
		got.DelayedAutoStart == want.DelayedAutoStart && got.LoadOrderGroup == "" && len(got.Dependencies) == 0
}
func (m *manager) owned(d Definition) (*mgr.Service, error) {
	s, err := m.scm.OpenService(d.Spec.Identity.ServiceName())
	if err != nil {
		return nil, err
	}
	cfg, err := s.Config()
	if err != nil || !sameConfig(cfg, config(d)) {
		s.Close()
		return nil, errors.Join(ErrConflict, err)
	}
	if err = plainService(s); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func plainService(s *mgr.Service) error {
	actions, err := s.RecoveryActions()
	if err != nil {
		return err
	}
	if len(actions) != 0 {
		return ErrConflict
	}
	command, err := s.RecoveryCommand()
	if err != nil {
		return err
	}
	if command != "" {
		return ErrConflict
	}
	message, err := s.RebootMessage()
	if err != nil {
		return err
	}
	if message != "" {
		return ErrConflict
	}
	// SERVICE_TRIGGER_INFO begins with a DWORD trigger count. Bound the native
	// buffer and reject triggers instead of adopting externally scheduled starts.
	buffer := make([]byte, 1024)
	var needed uint32
	err = windows.QueryServiceConfig2(s.Handle, windows.SERVICE_CONFIG_TRIGGER_INFO, &buffer[0], uint32(len(buffer)), &needed)
	if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		if needed < 4 || needed > 65536 {
			return ErrConflict
		}
		buffer = make([]byte, needed)
		err = windows.QueryServiceConfig2(s.Handle, windows.SERVICE_CONFIG_TRIGGER_INFO, &buffer[0], uint32(len(buffer)), &needed)
	}
	if err != nil {
		return err
	}
	if *(*uint32)(unsafe.Pointer(&buffer[0])) != 0 {
		return ErrConflict
	}
	return nil
}
func snapshot(s *mgr.Service) (Snapshot, error) {
	status, err := s.Query()
	if err != nil {
		return Snapshot{}, err
	}
	names := map[svc.State]string{svc.Stopped: "stopped", svc.StartPending: "start_pending", svc.StopPending: "stop_pending", svc.Running: "running", svc.ContinuePending: "continue_pending", svc.PausePending: "pause_pending", svc.Paused: "paused"}
	name, ok := names[status.State]
	if !ok {
		return Snapshot{}, ErrConflict
	}
	return Snapshot{name, status.ProcessId, status.Win32ExitCode, status.ServiceSpecificExitCode}, nil
}
func Inspect(ctx context.Context, s Spec) (Snapshot, error) {
	d, err := Render(s)
	if err != nil {
		return Snapshot{}, err
	}
	m, err := openManager(ctx, s.Identity)
	if err != nil {
		return Snapshot{}, err
	}
	defer m.close()
	service, err := m.owned(d)
	if err != nil {
		return Snapshot{}, err
	}
	defer service.Close()
	return snapshot(service)
}
func Install(ctx context.Context, s Spec) (Receipt, error) {
	d, err := Render(s)
	if err != nil {
		return Receipt{}, err
	}
	m, err := openManager(ctx, s.Identity)
	if err != nil {
		return Receipt{}, err
	}
	defer m.close()
	existing, err := m.scm.OpenService(s.Identity.ServiceName())
	if err == nil {
		defer existing.Close()
		cfg, e := existing.Config()
		if e != nil || !sameConfig(cfg, config(d)) {
			return Receipt{}, errors.Join(ErrConflict, e)
		}
		if e = plainService(existing); e != nil {
			return Receipt{}, e
		}
		return d.Receipt, nil
	}
	if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return Receipt{}, err
	}
	if err = ctx.Err(); err != nil {
		return Receipt{}, err
	}
	c := config(d)
	name, _ := windows.UTF16PtrFromString(s.Identity.ServiceName())
	display, _ := windows.UTF16PtrFromString(c.DisplayName)
	binary, _ := windows.UTF16PtrFromString(c.BinaryPathName)
	account, _ := windows.UTF16PtrFromString(c.ServiceStartName)
	// Direct creation retains evidence if a subsequent non-atomic config update
	// fails. The library convenience helper would delete the partial service.
	h, err := windows.CreateService(m.scm.Handle, name, display, windows.SERVICE_ALL_ACCESS, c.ServiceType, c.StartType, c.ErrorControl, binary, nil, nil, nil, account, nil)
	if err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	service := &mgr.Service{Name: s.Identity.ServiceName(), Handle: h}
	defer service.Close()
	if err = service.UpdateConfig(c); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	got, err := service.Config()
	if err != nil || !sameConfig(got, c) {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	if err = plainService(service); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	return d.Receipt, nil
}
func Replace(ctx context.Context, previous, next Spec) (Receipt, error) {
	old, err := Render(previous)
	if err != nil {
		return Receipt{}, err
	}
	d, err := Render(next)
	if err != nil || previous.Identity != next.Identity {
		return Receipt{}, ErrInvalid
	}
	m, err := openManager(ctx, next.Identity)
	if err != nil {
		return Receipt{}, err
	}
	defer m.close()
	service, err := m.owned(old)
	if err != nil {
		return Receipt{}, err
	}
	defer service.Close()
	status, err := snapshot(service)
	if err != nil {
		return Receipt{}, err
	}
	if status.State != "stopped" || status.ProcessID != 0 {
		return Receipt{}, ErrBusy
	}
	dependents, err := service.ListDependentServices(svc.Active)
	if err != nil {
		return Receipt{}, err
	}
	if len(dependents) != 0 {
		return Receipt{}, ErrBusy
	}
	if err = ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if err = service.UpdateConfig(config(d)); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	got, err := service.Config()
	if err != nil || !sameConfig(got, config(d)) {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	if err = plainService(service); err != nil {
		return d.Receipt, errors.Join(ErrUncertain, err)
	}
	return d.Receipt, nil
}
func Start(ctx context.Context, s Spec) (Snapshot, error) { return transition(ctx, s, true) }
func Stop(ctx context.Context, s Spec) (Snapshot, error)  { return transition(ctx, s, false) }
func transition(ctx context.Context, s Spec, start bool) (Snapshot, error) {
	d, err := Render(s)
	if err != nil {
		return Snapshot{}, err
	}
	seconds := s.StopTimeoutSeconds
	if start {
		seconds = s.StartTimeoutSeconds
	}
	call, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	m, err := openManager(call, s.Identity)
	if err != nil {
		return Snapshot{}, err
	}
	defer m.close()
	service, err := m.owned(d)
	if err != nil {
		return Snapshot{}, err
	}
	defer service.Close()
	before, err := snapshot(service)
	if err != nil {
		return Snapshot{}, err
	}
	target, source := "stopped", "running"
	if start {
		target, source = "running", "stopped"
	}
	if before.State == target {
		if start && before.ProcessID == 0 || !start && before.ProcessID != 0 {
			return before, ErrUncertain
		}
		return before, nil
	}
	if before.State != source {
		return before, ErrBusy
	}
	if start && before.ProcessID != 0 {
		return before, ErrBusy
	}
	if !start {
		dependents, e := service.ListDependentServices(svc.Active)
		if e != nil {
			return before, e
		}
		if len(dependents) != 0 {
			return before, ErrBusy
		}
	}
	if err = call.Err(); err != nil {
		return before, err
	}
	if start {
		err = service.Start()
	} else {
		_, err = service.Control(svc.Stop)
	}
	if err != nil {
		return before, errors.Join(ErrUncertain, err)
	}
	for {
		if err = call.Err(); err != nil {
			return Snapshot{}, errors.Join(ErrUncertain, err)
		}
		current, e := snapshot(service)
		if e != nil {
			return Snapshot{}, errors.Join(ErrUncertain, e)
		}
		if current.State == target {
			if !start && current.ProcessID != 0 || start && current.ProcessID == 0 {
				return current, ErrUncertain
			}
			return current, nil
		}
		if start && current.State == "stopped" {
			return current, errors.Join(ErrUncertain, ErrFailed)
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-call.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
