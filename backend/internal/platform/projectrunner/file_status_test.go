package projectrunner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFileStatusFreshQueryForHistoricalReceipt(t *testing.T) {
	p, _, _ := fixture()
	p.Binding.Protocol = FileProtocol
	old := p.IssuedAt.Add(-time.Hour)
	r := FileRequest{Binding: p.Binding, UnitID: p.Binding.StepID, Operation: ApplyFiles, Platform: p.Platform, ArtifactSHA256: strings.Repeat("a", 64), ArtifactSize: 128, IssuedAt: old, Deadline: old.Add(time.Minute)}
	q := FileStatusQuery{Type: FileStatusStream, ConnectionEpoch: 1, QueryID: p.Binding.RequestID, Request: r, IssuedAt: p.IssuedAt, Deadline: p.IssuedAt.Add(10 * time.Second)}
	if err := q.Fresh(p.IssuedAt); err != nil {
		t.Fatal(err)
	}
	sha, _ := r.Digest()
	receipt := FileStatusReceipt{QueryID: q.QueryID, ConnectionEpoch: 1, ObservedAt: q.IssuedAt, Receipt: FileReceipt{Binding: r.Binding, RequestSHA256: sha, State: Succeeded, Revision: 1, ManifestSHA256: strings.Repeat("b", 64), StartedAt: old, FinishedAt: old.Add(time.Second)}}
	raw, _ := json.Marshal(receipt)
	if _, err := DecodeFileStatusReceipt(raw, q); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []FileStatusQuery{
		{Type: q.Type, ConnectionEpoch: 2, QueryID: q.QueryID, Request: r, IssuedAt: q.IssuedAt, Deadline: q.Deadline},
		{Type: q.Type, ConnectionEpoch: 1, QueryID: p.Binding.RunID, Request: r, IssuedAt: q.IssuedAt, Deadline: q.Deadline},
	} {
		if receipt.Validate(bad) == nil {
			t.Fatal("foreign query accepted")
		}
	}
	if q.Fresh(q.Deadline) == nil {
		t.Fatal("expired read accepted")
	}
	raw, _ = json.Marshal(q)
	bad := strings.Replace(string(raw), `"queryId":`, `"command":"repair","queryId":`, 1)
	if _, err := DecodeFileStatusQuery([]byte(bad)); err == nil {
		t.Fatal("extra field accepted")
	}
	receipt.Receipt.FinishedAt = r.Deadline.Add(time.Second)
	if receipt.Validate(q) == nil {
		t.Fatal("historical late success accepted")
	}
	receipt.Receipt.FinishedAt = time.Time{}
	receipt.Receipt.ConfirmedAt = q.IssuedAt
	if receipt.Validate(q) != nil {
		t.Fatal("fresh confirmation of historical activation rejected")
	}
	receipt.Receipt.FinishedAt = old.Add(time.Second)
	if receipt.Validate(q) == nil {
		t.Fatal("fabricated original finish accepted alongside confirmation")
	}
	receipt.Receipt.FinishedAt = time.Time{}
	receipt.Receipt.ConfirmedAt = q.IssuedAt.Add(time.Second)
	if receipt.Validate(q) == nil {
		t.Fatal("future confirmation accepted")
	}
}
