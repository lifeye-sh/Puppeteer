package projectwindowsjob

import (
	"encoding/json"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

func TestPreparationControlUsesFreshAuthorityForExpiredRequest(t *testing.T) {
	s, original, _, _, _, _ := prepareFixture(t)
	original.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
	original.Files.Deadline = original.Files.IssuedAt.Add(time.Minute)
	now := time.Now().UTC()
	scope, _ := s.Digest()
	q := PreparationControl{Type: PreparationStatusStream, ConnectionEpoch: 3, ScopeSHA256: scope, QueryID: uuid.NewString(), Query: original.Query(), IssuedAt: now.Add(-time.Second), Deadline: now.Add(10 * time.Second)}
	if q.Fresh(now) != nil {
		t.Fatal("fresh query rejected")
	}
	finished := original.Files.IssuedAt.Add(time.Second)
	r := PreparationControlReceipt{Type: q.Type, QueryID: q.QueryID, ConnectionEpoch: q.ConnectionEpoch, ScopeSHA256: scope, ObservedAt: now, Status: PreparationStatus{RequestID: original.Files.Binding.RequestID, RequestSHA256: q.Query.RequestSHA256, State: "ready", Phase: "complete", StartedAt: original.Files.IssuedAt, FinishedAt: &finished}}
	r.Status.ConfigSHA256 = strings.Repeat("b", 64)
	r.Status.ManifestSHA256 = strings.Repeat("c", 64)
	raw, _ := json.Marshal(q)
	if _, err := DecodePreparationControl(raw); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(r)
	if _, err := DecodePreparationControlReceipt(raw, s, q); err != nil {
		t.Fatal(err)
	}
	if q.Fresh(q.Deadline) == nil {
		t.Fatal("expired fresh query accepted")
	}
	for _, mutate := range []func(*PreparationControlReceipt){
		func(r *PreparationControlReceipt) { r.Type = PreparationAbandonStream },
		func(r *PreparationControlReceipt) { r.QueryID = uuid.NewString() },
		func(r *PreparationControlReceipt) { r.ObservedAt = q.Deadline },
		func(r *PreparationControlReceipt) { r.Status.RequestSHA256 = strings.Repeat("a", 64) },
		func(r *PreparationControlReceipt) { r.Status.State = "running" },
		func(r *PreparationControlReceipt) { r.Status.ExecutionState = "running" },
		func(r *PreparationControlReceipt) { r.Status.Phase = "arbitrary" },
	} {
		bad := r
		mutate(&bad)
		if bad.Validate(s, q) == nil {
			t.Fatal("invalid control result accepted")
		}
	}
	q.Type = PreparationAbandonStream
	r.Type = q.Type
	if r.Validate(s, q) == nil {
		t.Fatal("ready result accepted as abandoned")
	}
	r.Status.State = "abandoned"
	r.Status.AbandonedAt = &now
	if r.Validate(s, q) != nil {
		t.Fatal("valid abandon rejected")
	}
	q.IssuedAt = original.Files.Deadline.Add(-time.Second)
	q.Deadline = q.IssuedAt.Add(10 * time.Second)
	if q.Validate() == nil {
		t.Fatal("unexpired preparation abandonment authorized")
	}
}
