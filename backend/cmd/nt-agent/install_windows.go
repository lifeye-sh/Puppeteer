//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

const agentServiceName = "NextTerminalAgent"
const agentServiceDisplay = "Next Terminal Agent"

var errAgentServiceDrift = errors.New("Windows Agent service ownership or configuration changed; refusing mutation")

type agentInstallation struct {
	Version int    `json:"version"`
	Root    string `json:"root"`
	AgentID string `json:"agentId"`
	SHA256  string `json:"sha256"`
}

type agentServiceHandle interface {
	Config() (mgr.Config, error)
	Query() (svc.Status, error)
	Start(...string) error
	Control(svc.Cmd) (svc.Status, error)
	Delete() error
	Close() error
}

type agentServiceManager interface {
	open() (agentServiceHandle, error)
	create(agentInstallation) (agentServiceHandle, error)
}

type localAgentSCM struct{ manager *mgr.Mgr }

func (m localAgentSCM) open() (agentServiceHandle, error) {
	return m.manager.OpenService(agentServiceName)
}
func (m localAgentSCM) create(i agentInstallation) (agentServiceHandle, error) {
	c := i.serviceConfig()
	return m.manager.CreateService(agentServiceName, filepath.Join(i.Root, "nt-agent.exe"), c,
		"--windows-service", "run", "--service-root", i.Root)
}

// A single private directory directly below a fixed drive avoids an untrusted
// ancestor renaming the executable path after the installer's handles close.
// Nested/custom paths need a separately verified ancestor ACL policy.
func validAgentServiceRoot(root string) bool {
	return len(root) == len(`C:\NT-PDR-Agent`) && root[0] >= 'A' && root[0] <= 'Z' && root[1:] == `:\NT-PDR-Agent`
}

func (i agentInstallation) serviceConfig() mgr.Config {
	args := []string{filepath.Join(i.Root, "nt-agent.exe"), "--windows-service", "run", "--service-root", i.Root}
	for n := range args {
		args[n] = syscall.EscapeArg(args[n])
	}
	return mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal, BinaryPathName: strings.Join(args, " "), ServiceStartName: "LocalSystem",
		DisplayName: agentServiceDisplay, Description: "Next Terminal Agent; device=" + i.AgentID}
}

func (i agentInstallation) checkService(h agentServiceHandle) error {
	c, err := h.Config()
	if err != nil {
		return err
	}
	want := i.serviceConfig()
	if c.ServiceType != want.ServiceType || c.StartType != want.StartType || c.ErrorControl != want.ErrorControl ||
		c.BinaryPathName != want.BinaryPathName || c.ServiceStartName != want.ServiceStartName ||
		c.DisplayName != want.DisplayName || c.Description != want.Description || c.LoadOrderGroup != "" ||
		len(c.Dependencies) != 0 || c.DelayedAutoStart || c.SidType != windows.SERVICE_SID_TYPE_NONE {
		return errAgentServiceDrift
	}
	return nil
}

type agentServiceResult struct {
	Service   string `json:"service"`
	Action    string `json:"action"`
	State     string `json:"state"`
	ProcessID uint32 `json:"processId,omitempty"`
}

func agentServiceState(s svc.Status) string {
	switch s.State {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "starting"
	case svc.StopPending:
		return "stopping"
	case svc.Running:
		return "running"
	default:
		return "unknown"
	}
}

// No optimistic completion: mutations are followed by SCM observations. A
// timeout leaves the observed operation unresolved and never kills a process.
func manageAgentService(ctx context.Context, m agentServiceManager, i agentInstallation, action string) (agentServiceResult, error) {
	r := agentServiceResult{Service: agentServiceName, Action: action, State: "unknown"}
	if action != "install" && action != "status" && action != "start" && action != "stop" && action != "uninstall" {
		return r, errors.New("invalid Windows service action")
	}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	h, err := m.open()
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		if action != "install" {
			r.State = "absent"
			if action == "status" || action == "uninstall" {
				return r, nil
			}
			return r, errors.New("Windows Agent service is not installed")
		}
		if err = ctx.Err(); err != nil {
			return r, err
		}
		h, err = m.create(i)
	}
	if err != nil {
		return r, err
	}
	defer h.Close()
	if err = i.checkService(h); err != nil {
		return r, err
	}
	s, err := h.Query()
	if err != nil {
		return r, err
	}
	r.State, r.ProcessID = agentServiceState(s), s.ProcessId
	if action == "status" || action == "install" {
		return r, nil
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	// Recheck immediately before side effects. An external privileged operator
	// can still race SCM; this command never claims to lock the entire SCM.
	if err = i.checkService(h); err != nil {
		return r, err
	}
	if action == "uninstall" {
		if s.State != svc.Stopped || s.ProcessId != 0 {
			return r, errors.New("stop and verify Windows Agent before uninstalling")
		}
		if err = h.Delete(); err != nil {
			return r, err
		}
		r.State = "delete_pending" // Other SCM handles may defer actual deletion.
		return r, nil
	}
	want := svc.Running
	if action == "start" {
		if s.State == svc.Running {
			if s.ProcessId == 0 {
				return r, errors.New("Windows Agent running state has no process identity")
			}
			return r, nil
		}
		if s.State != svc.Stopped && s.State != svc.StartPending {
			return r, errors.New("Windows Agent is in a conflicting transition")
		}
		if s.State == svc.Stopped {
			if err = h.Start(); err != nil {
				return r, err
			}
		}
	} else {
		want = svc.Stopped
		if s.State == svc.Stopped && s.ProcessId == 0 {
			return r, nil
		}
		if s.State != svc.Running && s.State != svc.StopPending {
			return r, errors.New("Windows Agent is in a conflicting transition")
		}
		if s.State == svc.Running {
			if _, err = h.Control(svc.Stop); err != nil {
				return r, err
			}
		}
	}
	for {
		if err = ctx.Err(); err != nil {
			return r, err
		}
		if err = i.checkService(h); err != nil {
			return r, err
		}
		s, err = h.Query()
		if err != nil {
			return r, err
		}
		r.State, r.ProcessID = agentServiceState(s), s.ProcessId
		if s.State == want && ((want == svc.Stopped && s.ProcessId == 0) || (want == svc.Running && s.ProcessId != 0)) {
			return r, nil
		}
		if action == "start" && s.State == svc.Stopped {
			return r, errors.New("Windows Agent stopped before startup completed")
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return r, ctx.Err()
		case <-timer.C:
		}
	}
}

func openAgentInstallTree(root string, create bool) (*winprivate.MachineTree, error) {
	if !validAgentServiceRoot(root) {
		return nil, errors.New(`service root must be X:\NT-PDR-Agent on a local fixed NTFS drive`)
	}
	if err := (winprivate.MachineStore{}).CheckInstallParent(root); err != nil {
		return nil, err
	}
	if create {
		if err := (winprivate.MachineStore{}).CreateDirectory(root); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return (winprivate.MachineStore{}).OpenTree(r)
}

func readAgentDistribution(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() || s.Size() < 1 || s.Size() > projectwrapper.MaxExecutableBytes {
		return nil, errors.New("invalid Agent executable")
	}
	return io.ReadAll(io.LimitReader(f, projectwrapper.MaxExecutableBytes+1))
}

func ensureAgentInstallFile(t *winprivate.MachineTree, name string, raw []byte) error {
	old, err := t.ReadFile(name, winprivate.MaxTreeFileBytes)
	defer clear(old)
	if err == nil {
		if !bytes.Equal(old, raw) {
			return errAgentServiceDrift
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return t.CreateFile(name, raw)
}

func stageAgentInstallation(ctx context.Context, t *winprivate.MachineTree, root string, config, binary []byte) (agentInstallation, error) {
	i := agentInstallation{Version: 1, Root: root}
	if _, err := prepareWindowsConfig(ctx, filepath.Join(root, "agent.json"), config); err != nil {
		return i, err
	}
	var c agent.Config
	if err := json.Unmarshal(config, &c); err != nil {
		return i, err
	}
	i.AgentID = c.AgentID
	hash := sha256.Sum256(binary)
	i.SHA256 = hex.EncodeToString(hash[:])
	if err := projectwrapper.ValidateExecutable(binary, i.SHA256, runtime.GOARCH); err != nil {
		return i, err
	}
	manifest, _ := json.Marshal(i)
	// The final manifest is the durable install intent. Exact partial writes
	// may be resumed; different artifacts/configurations are never overwritten.
	for _, f := range []struct {
		name string
		raw  []byte
	}{{"nt-agent.exe", binary}, {"agent.json", config}, {"installation.json", manifest}} {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		if err := ensureAgentInstallFile(t, f.name, f.raw); err != nil {
			return i, err
		}
	}
	return i, nil
}

func loadAgentInstallation(ctx context.Context, t *winprivate.MachineTree, root string) (agentInstallation, error) {
	var i agentInstallation
	raw, err := t.ReadFile("installation.json", 4096)
	if err != nil {
		return i, err
	}
	if err = json.Unmarshal(raw, &i); err != nil {
		return i, errAgentServiceDrift
	}
	canonical, _ := json.Marshal(i)
	if !bytes.Equal(raw, canonical) || i.Version != 1 || i.Root != root {
		return i, errAgentServiceDrift
	}
	binary, err := t.ReadFile("nt-agent.exe", projectwrapper.MaxExecutableBytes)
	if err != nil {
		return i, err
	}
	if err = projectwrapper.ValidateExecutable(binary, i.SHA256, runtime.GOARCH); err != nil {
		return i, err
	}
	config, err := t.ReadFile("agent.json", winprivate.MaxBytes)
	if err != nil {
		return i, err
	}
	defer clear(config)
	if _, err = prepareWindowsConfig(ctx, filepath.Join(root, "agent.json"), config); err != nil {
		return i, err
	}
	var c agent.Config
	if err = json.Unmarshal(config, &c); err != nil || c.AgentID != i.AgentID {
		return i, errAgentServiceDrift
	}
	return i, nil
}

func windowsServiceCommand(ctx context.Context, action, root, sourceConfig string) error {
	if action == "run" {
		return runInstalledWindowsService(root)
	}
	if action != "install" && action != "status" && action != "start" && action != "stop" && action != "uninstall" {
		return errors.New("invalid Windows service action")
	}
	// Validate the source before creating any persistent installation files.
	var config, binary []byte
	if action == "install" {
		if !windowsProvisionPath(sourceConfig) {
			return errors.New("installation requires an absolute machine-private config path")
		}
		var err error
		config, err = (winprivate.MachineStore{}).Read(sourceConfig)
		if err != nil {
			return errors.New("machine-private source configuration unavailable")
		}
		defer clear(config)
		if _, err = prepareWindowsConfig(ctx, sourceConfig, config); err != nil {
			return err
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		binary, err = readAgentDistribution(executable)
		if err != nil {
			return err
		}
	}
	tree, err := openAgentInstallTree(root, action == "install")
	if err != nil {
		return err
	}
	defer tree.Close()
	lock, err := tree.Lock(ctx, "installer.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var i agentInstallation
	if action == "install" {
		i, err = stageAgentInstallation(ctx, tree, root, config, binary)
	} else {
		i, err = loadAgentInstallation(ctx, tree, root)
	}
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	result, err := manageAgentService(ctx, localAgentSCM{m}, i, action)
	// Always expose the last observation, including unresolved transitions.
	if outputErr := json.NewEncoder(os.Stdout).Encode(result); err == nil {
		err = outputErr
	}
	return err
}

func runInstalledWindowsService(root string) error {
	if err := winprivate.RequireLocalSystem(); err != nil {
		return err
	}
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return errors.New("Windows service run entry requires SCM")
	}
	if !validAgentServiceRoot(root) {
		return errAgentServiceDrift
	}
	executable, err := os.Executable()
	if err != nil || !strings.EqualFold(executable, filepath.Join(root, "nt-agent.exe")) {
		return errAgentServiceDrift
	}
	handler := newWindowsService(filepath.Join(root, "agent.json"))
	prepare := handler.prepare
	handler.prepare = func(ctx context.Context) (func(context.Context) error, error) {
		tree, err := openAgentInstallTree(root, false)
		if err != nil {
			return nil, err
		}
		defer tree.Close()
		i, err := loadAgentInstallation(ctx, tree, root)
		if err != nil {
			return nil, err
		}
		m, err := mgr.Connect()
		if err != nil {
			return nil, err
		}
		defer m.Disconnect()
		h, err := m.OpenService(agentServiceName)
		if err != nil {
			return nil, err
		}
		defer h.Close()
		if err = i.checkService(h); err != nil {
			return nil, fmt.Errorf("service validation failed: %w", err)
		}
		return prepare(ctx)
	}
	return svc.Run(agentServiceName, handler)
}
