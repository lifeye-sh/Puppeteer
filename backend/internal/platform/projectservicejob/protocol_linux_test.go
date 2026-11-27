//go:build linux

package projectservicejob

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
	"time"
)

func TestServiceProtocolBindingAndStrictFields(t *testing.T) {
	root, s, q, data := fixture(t)
	scope, _ := s.Digest()
	message := Message{Type: Stream, ConnectionEpoch: 1, ScopeSHA256: scope, Request: q}
	raw, _ := json.Marshal(message)
	if _, e := DecodeMessage(raw); e != nil {
		t.Fatal(e)
	}
	bad := strings.Replace(string(raw), `"type":`, `"extra":true,"type":`, 1)
	if _, e := DecodeMessage([]byte(bad)); e == nil {
		t.Fatal("unknown field accepted")
	}
	bad = strings.Replace(string(raw), `"type":`, `"type":"other","type":`, 1)
	if _, e := DecodeMessage([]byte(bad)); e == nil {
		t.Fatal("duplicate key accepted")
	}
	record, e := execute(context.Background(), root, s, q, data, func(context.Context) error { return nil }, &fakeDriver{})
	if e != nil {
		t.Fatal(e)
	}
	receipt, e := record.Receipt(s)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ = json.Marshal(receipt)
	if _, e = DecodeReceipt(raw, s, q); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	query := StatusQuery{Type: StatusStream, ConnectionEpoch: 1, QueryID: uuid.NewString(), ScopeSHA256: scope, Request: q, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
	status := StatusReceipt{QueryID: query.QueryID, ConnectionEpoch: 1, ObservedAt: now, Receipt: receipt}
	statusRaw, _ := json.Marshal(status)
	if _, e = DecodeStatusReceipt(statusRaw, s, query); e != nil {
		t.Fatal(e)
	}
	status.QueryID = uuid.NewString()
	if status.Validate(s, query) == nil {
		t.Fatal("foreign query receipt accepted")
	}
	query.Deadline = now.Add(time.Minute)
	if query.Validate() == nil {
		t.Fatal("unbounded query accepted")
	}
	missing := receipt
	missing.Steps = missing.Steps[1:]
	if missing.Validate(s, q) == nil {
		t.Fatal("incomplete steps accepted")
	}
	receipt.Binding.LeaseEpoch++
	if receipt.Validate(s, q) == nil {
		t.Fatal("foreign lease accepted")
	}
	if e = projectrunner.DecodeBounded(raw, nil); e == nil {
		t.Fatal("nil decoder accepted")
	}
}
