//go:build windows

package projectscm

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"testing"
)

func TestWindowsReservedSIDBeforeInstallation(t *testing.T) {
	id := Identity{ProjectID: "7143acdf-0edb-44be-a70a-f316e67919d4", UnitID: "2759c6a6-8eec-4a42-b33b-d8a5e193f799", Name: "sid-probe"}
	// The fixed fixture must not already exist; only SCM_CONNECT and service
	// QUERY_CONFIG rights are requested. No create/config/start permissions.
	h, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		t.Fatal(e)
	}
	manager := &mgr.Mgr{Handle: h}
	defer manager.Disconnect()
	name, e := windows.UTF16PtrFromString(id.ServiceName())
	if e != nil {
		t.Fatal(e)
	}
	service, e := windows.OpenService(h, name, windows.SERVICE_QUERY_CONFIG)
	if e == nil {
		windows.CloseServiceHandle(service)
		t.Fatal("reserved fixture already installed")
	}
	if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Fatal(e)
	}
	sid, e := ReservedSID(context.Background(), id)
	if e != nil || sid != "S-1-5-80-2217514781-2885400544-1822010484-134966764-3220390495" {
		t.Fatal(sid, e)
	}
	again, e := ReservedSID(context.Background(), id)
	if e != nil || again != sid {
		t.Fatal(again, e)
	}
	changed := id
	changed.Name = "sid-other"
	other, e := ReservedSID(context.Background(), changed)
	if e != nil || other == sid {
		t.Fatal(other, e)
	}
	service, e = windows.OpenService(h, name, windows.SERVICE_QUERY_CONFIG)
	if e == nil {
		windows.CloseServiceHandle(service)
		t.Fatal("read-only SID lookup installed a service")
	}
	if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = ReservedSID(canceled, id); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	id.Name = "../other"
	if _, e = ReservedSID(context.Background(), id); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
}
