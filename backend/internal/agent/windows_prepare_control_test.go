package agent

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowsPreparationControlFreshLeaseAndReplay(t *testing.T) {
	for _, kind := range []string{"status", "abandon", "not-received", "ready-evidence", "v1", "replay", "wrong-scope", "expired-query", "active-original"} {
		t.Run(kind, func(t *testing.T) {
			c, original := windowsPreparationFixture(t)
			s := c.WindowsServiceUnits[0].Scope
			if kind != "active-original" {
				original.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
				original.Files.Deadline = original.Files.IssuedAt.Add(time.Minute)
			}
			now := time.Now().UTC()
			scope, _ := s.Digest()
			q := projectwindowsjob.PreparationControl{Type: projectwindowsjob.PreparationStatusStream, ConnectionEpoch: 1, ScopeSHA256: scope, QueryID: uuid.NewString(), Query: original.Query(), IssuedAt: now.Add(-time.Second), Deadline: now.Add(10 * time.Second)}
			attempts := &probeAttempts{seen: map[string]time.Time{}}
			switch kind {
			case "abandon", "not-received", "active-original":
				q.Type = projectwindowsjob.PreparationAbandonStream
			case "v1":
				q.Type = "project-windows.prepare.status.v1"
			case "replay":
				attempts.claim(q.QueryID, q.Deadline, now)
			case "wrong-scope":
				q.ScopeSHA256 = original.Files.ArtifactSHA256
			case "expired-query":
				q.IssuedAt = now.Add(-12 * time.Second)
				q.Deadline = now.Add(-time.Second)
			}
			raw, _ := json.Marshal(q)
			client, server := preparationStreams(t)
			done := make(chan struct{})
			var calls atomic.Int32
			fake := func(ctx context.Context, u WindowsServiceUnit, query projectwindowsjob.PreparationControl, guard func(context.Context) error) (projectwindowsjob.PreparationStatus, error) {
				calls.Add(1)
				if err := guard(ctx); err != nil {
					return projectwindowsjob.PreparationStatus{}, err
				}
				if u.Scope != s || query.Query != original.Query() {
					return projectwindowsjob.PreparationStatus{}, projectrunner.ErrDenied
				}
				status := projectwindowsjob.PreparationStatus{RequestID: original.Files.Binding.RequestID, RequestSHA256: original.Query().RequestSHA256, State: "unknown", Phase: "publishing", StartedAt: original.Files.IssuedAt}
				if query.Type == projectwindowsjob.PreparationAbandonStream {
					at := time.Now().UTC()
					status.State = "abandoned"
					status.AbandonedAt = &at
				}
				if kind == "not-received" {
					status.Phase = "not_received"
					status.StartedAt = time.Time{}
				}
				if kind == "ready-evidence" {
					finished := original.Files.IssuedAt.Add(time.Second)
					status.State, status.Phase, status.FinishedAt = "ready", "complete", &finished
					status.ConfigSHA256, status.ManifestSHA256 = original.Files.ArtifactSHA256, original.Files.ArtifactSHA256
				}
				return status, nil
			}
			go func() {
				defer close(done)
				defer server.Close()
				serveWindowsPreparationControlWith(context.Background(), server, 1, c, attempts, raw, original.Files.Platform, fake)
			}()
			response, err := projectrunner.ReadProbeFrame(client)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("control stream retained slot")
			}
			if kind == "status" || kind == "abandon" || kind == "not-received" || kind == "ready-evidence" {
				if err != nil || calls.Load() != 1 {
					t.Fatal(err, calls.Load())
				}
				if _, err = projectwindowsjob.DecodePreparationControlReceipt(response, s, q); err != nil {
					t.Fatal(err)
				}
			} else if err == nil || calls.Load() != 0 {
				t.Fatal("invalid control reached local journal")
			}
		})
	}
}
