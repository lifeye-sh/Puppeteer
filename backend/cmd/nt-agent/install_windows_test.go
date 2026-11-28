//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/winprivate"
)

type fakeAgentService struct {
	config                          mgr.Config
	state                           svc.Status
	starts, stops, deletes, queries int
	fail                            error
	hang                            bool
	driftOnSecondCheck              bool
	checks                          int
}

func (f *fakeAgentService) Config() (mgr.Config, error) {
	f.checks++
	c := f.config
	if f.driftOnSecondCheck && f.checks >= 2 {
		c.BinaryPathName = "external.exe"
	}
	return c, nil
}
func (f *fakeAgentService) Query() (svc.Status, error) { f.queries++; return f.state, nil }
func (f *fakeAgentService) Close() error               { return nil }
func (f *fakeAgentService) Start(...string) error {
	f.starts++
	if f.fail != nil {
		return f.fail
	}
	f.state = svc.Status{State: svc.Running, ProcessId: 81}
	if f.hang {
		f.state = svc.Status{State: svc.StartPending}
	}
	return nil
}
func (f *fakeAgentService) Control(cmd svc.Cmd) (svc.Status, error) {
	if cmd != svc.Stop {
		panic("unexpected control")
	}
	f.stops++
	if f.fail != nil {
		return f.state, f.fail
	}
	f.state = svc.Status{State: svc.Stopped}
	if f.hang {
		f.state = svc.Status{State: svc.StopPending, ProcessId: 81}
	}
	return f.state, nil
}
func (f *fakeAgentService) Delete() error { f.deletes++; return f.fail }

type fakeAgentSCM struct {
	service *fakeAgentService
	absent  bool
	created int
	err     error
}

func (m *fakeAgentSCM) open() (agentServiceHandle, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.absent {
		return nil, windows.ERROR_SERVICE_DOES_NOT_EXIST
	}
	return m.service, nil
}
func (m *fakeAgentSCM) create(i agentInstallation) (agentServiceHandle, error) {
	m.created++
	m.absent = false
	m.service = &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Stopped}}
	return m.service, nil
}
func installationFixture() agentInstallation {
	return agentInstallation{Version: 1, Root: `C:\NT-PDR-Agent`, AgentID: serviceFixture().AgentID}
}

func TestWindowsAgentInstallationLifecycle(t *testing.T) {
	i := installationFixture()
	m := &fakeAgentSCM{absent: true}
	for _, action := range []string{"install", "install", "status", "start", "start", "status", "stop", "stop", "uninstall"} {
		r, err := manageAgentService(context.Background(), m, i, action)
		if err != nil {
			t.Fatal(action, err)
		}
		if action == "uninstall" && r.State != "delete_pending" {
			t.Fatal("claimed immediate removal", r)
		}
	}
	if m.created != 1 || m.service.starts != 1 || m.service.stops != 1 || m.service.deletes != 1 {
		t.Fatalf("repeated effects: %+v %+v", m, m.service)
	}
	if m.service.config.ServiceStartName != "LocalSystem" || m.service.config.StartType != mgr.StartAutomatic {
		t.Fatal("wrong service identity")
	}
	m.absent = true
	for _, action := range []string{"status", "uninstall"} {
		r, err := manageAgentService(context.Background(), m, i, action)
		if err != nil || r.State != "absent" {
			t.Fatal(r, err)
		}
	}
}

func TestWindowsAgentInstallationRejectsDrift(t *testing.T) {
	i := installationFixture()
	for name, change := range map[string]func(*mgr.Config){
		"path":        func(c *mgr.Config) { c.BinaryPathName += " --endpoint https://other" },
		"account":     func(c *mgr.Config) { c.ServiceStartName = "LocalService" },
		"type":        func(c *mgr.Config) { c.ServiceType |= windows.SERVICE_INTERACTIVE_PROCESS },
		"description": func(c *mgr.Config) { c.Description = "external" },
		"startup":     func(c *mgr.Config) { c.StartType = mgr.StartManual },
		"dependency":  func(c *mgr.Config) { c.Dependencies = []string{"other"} },
		"sid":         func(c *mgr.Config) { c.SidType = windows.SERVICE_SID_TYPE_UNRESTRICTED },
	} {
		t.Run(name, func(t *testing.T) {
			for _, action := range []string{"install", "start", "stop", "uninstall", "status"} {
				f := &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Stopped}}
				change(&f.config)
				m := &fakeAgentSCM{service: f}
				if _, err := manageAgentService(context.Background(), m, i, action); !errors.Is(err, errAgentServiceDrift) {
					t.Fatal(action, err)
				}
				if m.created+f.starts+f.stops+f.deletes != 0 {
					t.Fatal("mutated unowned service")
				}
			}
		})
	}
	f := &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Stopped}, driftOnSecondCheck: true}
	if _, err := manageAgentService(context.Background(), &fakeAgentSCM{service: f}, i, "start"); !errors.Is(err, errAgentServiceDrift) || f.starts != 0 {
		t.Fatal("missed late drift", err)
	}
}

func TestWindowsAgentInstallationUncertainState(t *testing.T) {
	i := installationFixture()
	missingPID := &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Running}}
	if _, err := manageAgentService(context.Background(), &fakeAgentSCM{service: missingPID}, i, "start"); err == nil {
		t.Fatal("running without a PID accepted")
	}
	for _, action := range []string{"start", "stop"} {
		f := &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Stopped}, hang: true}
		if action == "stop" {
			f.state = svc.Status{State: svc.Running, ProcessId: 81}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		r, err := manageAgentService(ctx, &fakeAgentSCM{service: f}, i, action)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || (r.State != "starting" && r.State != "stopping") {
			t.Fatal("invented completion", r, err)
		}
		if f.deletes != 0 || f.starts+f.stops != 1 {
			t.Fatal("retried uncertain effect")
		}
	}
	f := &fakeAgentService{config: i.serviceConfig(), state: svc.Status{State: svc.Running, ProcessId: 81}}
	if _, err := manageAgentService(context.Background(), &fakeAgentSCM{service: f}, i, "uninstall"); err == nil || f.deletes != 0 || f.stops != 0 {
		t.Fatal("uninstalled running service")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manageAgentService(ctx, &fakeAgentSCM{service: f}, i, "stop"); !errors.Is(err, context.Canceled) || f.stops != 0 {
		t.Fatal(err)
	}
	m := &fakeAgentSCM{err: windows.ERROR_ACCESS_DENIED}
	if _, err := manageAgentService(context.Background(), m, i, "install"); !errors.Is(err, windows.ERROR_ACCESS_DENIED) || m.created != 0 {
		t.Fatal("access denied treated as absent", err)
	}
}

func installationPE() []byte {
	raw := make([]byte, 1024)
	copy(raw, "MZ")
	binary.LittleEndian.PutUint32(raw[0x3c:], 0x80)
	copy(raw[0x80:], "PE\x00\x00")
	machine := uint16(0x8664)
	if runtime.GOARCH == "arm64" {
		machine = 0xaa64
	}
	binary.LittleEndian.PutUint16(raw[0x84:], machine)
	binary.LittleEndian.PutUint16(raw[0x94:], 240)
	binary.LittleEndian.PutUint16(raw[0x96:], 0x0022)
	binary.LittleEndian.PutUint16(raw[0x98:], 0x20b)
	binary.LittleEndian.PutUint32(raw[0xa8:], 0x1000)
	binary.LittleEndian.PutUint16(raw[0xdc:], 3)
	binary.LittleEndian.PutUint32(raw[0x104:], 16)
	return raw
}

func TestWindowsAgentInstallationPrivateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := winprivate.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tree, err := winprivate.OpenUserTree(r)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	root := installationFixture().Root
	config, _ := json.Marshal(serviceFixture())
	binary := installationPE()
	first, err := stageAgentInstallation(context.Background(), tree, root, config, binary)
	if err != nil {
		t.Fatal(err)
	}
	second, err := stageAgentInstallation(context.Background(), tree, root, config, binary)
	if err != nil || first != second {
		t.Fatal("exact retry", err)
	}
	loaded, err := loadAgentInstallation(context.Background(), tree, root)
	if err != nil || loaded != first {
		t.Fatal("reopen", err)
	}
	binary[len(binary)-1] = 1
	if _, err = stageAgentInstallation(context.Background(), tree, root, config, binary); !errors.Is(err, errAgentServiceDrift) {
		t.Fatal("overwrote binary", err)
	}
	c := serviceFixture()
	c.DeviceKey = string(bytes.Repeat([]byte("b"), 64))
	rotated, _ := json.Marshal(c)
	if err = tree.ReplaceFile("agent.json", rotated); err != nil {
		t.Fatal(err)
	}
	if _, err = loadAgentInstallation(context.Background(), tree, root); err != nil {
		t.Fatal("legitimate rotation invalidated ownership", err)
	}
	c.AgentID = "74300011-0101-4101-8101-010101010101"
	changed, _ := json.Marshal(c)
	if err = tree.ReplaceFile("agent.json", changed); err != nil {
		t.Fatal(err)
	}
	if _, err = loadAgentInstallation(context.Background(), tree, root); !errors.Is(err, errAgentServiceDrift) {
		t.Fatal("adopted different device", err)
	}
}

func TestWindowsAgentInstallationRootAndIdentity(t *testing.T) {
	for _, path := range []string{`C:\NT-PDR-Agent`, `D:\NT-PDR-Agent`} {
		if !validAgentServiceRoot(path) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"", `C:\Users\user\NT-PDR-Agent`, `C:\NT-PDR-Agent\`, `C:\NT-PDR-Agent.`, `C:\NT-PDR-Agent:ads`, `\\server\NT-PDR-Agent`, `c:\NT-PDR-Agent`, `C:\other`} {
		if validAgentServiceRoot(path) {
			t.Fatal(path)
		}
	}
	if winprivate.RequireLocalSystem() != nil {
		if err := runInstalledWindowsService(`C:\NT-PDR-Agent`); !errors.Is(err, winprivate.ErrServiceIdentity) {
			t.Fatal("ordinary account entered SCM runner", err)
		}
	}
}

func TestWindowsAgentInstallationPartialAndCorruptFiles(t *testing.T) {
	root := installationFixture().Root
	config, _ := json.Marshal(serviceFixture())
	for _, mode := range []string{"partial", "invalid-image", "hash-drift", "manifest-drift", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			tree := enrollmentTree(t)
			image := installationPE()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "invalid-image" {
				image = []byte("not a PE")
			}
			if mode == "canceled" {
				cancel()
			}
			if mode == "partial" {
				if err := tree.CreateFile("nt-agent.exe", image); err != nil {
					t.Fatal(err)
				}
			}
			_, err := stageAgentInstallation(ctx, tree, root, config, image)
			if mode == "invalid-image" || mode == "canceled" {
				if err == nil {
					t.Fatal("invalid installation accepted")
				}
				names, err := tree.Names(10)
				if err != nil || len(names) != 0 {
					t.Fatal("changed files before validation", names, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "hash-drift" {
				image[len(image)-1] = 9
				if err = tree.ReplaceFile("nt-agent.exe", image); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "manifest-drift" {
				raw, err := tree.ReadFile("installation.json", 4096)
				if err != nil {
					t.Fatal(err)
				}
				if err = tree.ReplaceFile("installation.json", append(raw, ' ')); err != nil {
					t.Fatal(err)
				}
			}
			_, err = loadAgentInstallation(context.Background(), tree, root)
			if mode == "partial" && err != nil {
				t.Fatal("partial exact install did not resume", err)
			}
			if mode != "partial" && err == nil {
				t.Fatal("corrupt installation accepted")
			}
		})
	}
}
