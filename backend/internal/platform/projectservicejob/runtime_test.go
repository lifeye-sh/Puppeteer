//go:build linux

package projectservicejob

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestRuntimeObservationBindingAndContradictions(t *testing.T) {
	root, s, q, data := fixture(t)
	record, e := execute(context.Background(), root, s, q, data, func(context.Context) error { return nil }, &fakeDriver{})
	if e != nil {
		t.Fatal(e)
	}
	receipt, e := record.Receipt(s)
	if e != nil {
		t.Fatal(e)
	}
	scope, _ := s.Digest()
	now := time.Now().UTC()
	query := RuntimeQuery{Type: RuntimeStream, ConnectionEpoch: 1, QueryID: uuid.NewString(), ScopeSHA256: scope, Request: q, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
	good := RuntimeReceipt{QueryID: query.QueryID, ConnectionEpoch: 1, ObservedAt: now, Receipt: receipt, ActiveState: "active", MainPID: 7, Health: "not_configured", StartupEnabled: true, StartupMatches: true}
	raw, e := json.Marshal(good)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = DecodeRuntimeReceipt(raw, s, query); e != nil {
		t.Fatal("valid runtime rejected", e)
	}
	for _, mutate := range []func(*RuntimeReceipt){
		func(r *RuntimeReceipt) { r.Health = "not_running" },
		func(r *RuntimeReceipt) { r.ActiveState = "inactive" },
		func(r *RuntimeReceipt) { r.MainPID = 0 },
		func(r *RuntimeReceipt) { r.ActiveState = "activating" },
		func(r *RuntimeReceipt) { r.Health = "external-command" },
		func(r *RuntimeReceipt) { r.ConnectionEpoch++ },
		func(r *RuntimeReceipt) { r.QueryID = uuid.NewString() },
		func(r *RuntimeReceipt) { r.ObservedAt = query.Deadline },
		func(r *RuntimeReceipt) { r.Receipt.Binding.RunID = uuid.NewString() },
	} {
		bad := good
		mutate(&bad)
		if bad.Validate(s, query) == nil {
			t.Fatal("altered runtime accepted")
		}
	}
	good.ActiveState = "inactive"
	good.MainPID = 0
	good.Health = "not_running"
	if e = good.Validate(s, query); e != nil {
		t.Fatal("valid stopped observation rejected", e)
	}
}
