package agent

import (
	"context"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
	"time"
)

func localProbeFixture() (Config, projectrunner.Request) {
	c := Config{AgentID: uuid.NewString(), ProbeAssetID: uuid.NewString()}
	now := time.Now().UTC().Add(-time.Second)
	q := projectrunner.Request{Binding: projectrunner.Binding{Protocol: projectrunner.Protocol, RequestID: uuid.NewString(), ProjectID: uuid.NewString(), PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: c.ProbeAssetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: c.AgentID, LeaseEpoch: 1}, Operation: projectrunner.ProbeHost, Platform: projectrunner.LocalPlatform(), IssuedAt: now, Deadline: now.Add(time.Minute)}
	return c, q
}
func TestProbeLocalScopeAndReplay(t *testing.T) {
	if !projectrunner.LocalPlatform().Known() {
		t.Skip("unsupported collector")
	}
	c, q := localProbeFixture()
	cache := &probeAttempts{seen: map[string]time.Time{}}
	for _, change := range []func(*projectrunner.Request){func(q *projectrunner.Request) { q.Binding.TargetID = uuid.NewString() }, func(q *projectrunner.Request) { q.Binding.RunnerID = uuid.NewString() }, func(q *projectrunner.Request) { q.Operation = "script.run" }, func(q *projectrunner.Request) { q.Platform.Architecture = "unsupported" }, func(q *projectrunner.Request) {
		q.IssuedAt = q.IssuedAt.Add(-2 * time.Minute)
		q.Deadline = q.Deadline.Add(-2 * time.Minute)
	}} {
		bad := q
		change(&bad)
		if _, err := executeProbe(context.Background(), c, bad, cache); err == nil {
			t.Fatal("invalid scope executed")
		}
	}
	disabled := c
	disabled.ProbeAssetID = ""
	if _, err := executeProbe(context.Background(), disabled, q, cache); err == nil {
		t.Fatal("default opt-out bypassed")
	}
	rc, err := executeProbe(context.Background(), c, q, cache)
	if err != nil || rc.Validate(q) != nil || rc.State != projectrunner.Succeeded {
		t.Fatal(rc, err)
	}
	if _, err = executeProbe(context.Background(), c, q, cache); err == nil {
		t.Fatal("connection replay accepted")
	}
	for len(cache.seen) < 128 {
		cache.seen[uuid.NewString()] = q.Deadline
	}
	next := q
	next.Binding.RequestID = uuid.NewString()
	if _, err = executeProbe(context.Background(), c, next, cache); err == nil {
		t.Fatal("unbounded replay cache")
	}
	if !cache.claim(uuid.NewString(), q.Deadline.Add(time.Minute), q.Deadline) {
		t.Fatal("expired entries not reclaimed")
	}
}
