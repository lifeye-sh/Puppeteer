package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func windowsExecutionFixture(t *testing.T, kind string) (Config, projectwindowsjob.ExecutionMessage, projectwindowsjob.Record) {
	c, prep := windowsPreparationFixture(t)
	c.WindowsServiceUnits[0].AllowServiceExecution = true
	s := c.WindowsServiceUnits[0].Scope
	if kind != projectwindowsjob.ExecutionStream {
		prep.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
		prep.Files.Deadline = prep.Files.IssuedAt.Add(time.Minute)
	}
	q := projectwindowsjob.PreparedExecution{Preparation: prep.Query(), ConfigSHA256: strings.Repeat("c", 64), ManifestSHA256: strings.Repeat("d", 64)}
	hash, _ := s.Digest()
	m := projectwindowsjob.ExecutionMessage{Type: kind, ConnectionEpoch: 3, ScopeSHA256: hash, QueryID: uuid.NewString(), Request: q, IssuedAt: prep.Files.IssuedAt, Deadline: prep.Files.Deadline}
	if kind != projectwindowsjob.ExecutionStream {
		m.IssuedAt = time.Now().UTC().Add(-time.Second)
		m.Deadline = m.IssuedAt.Add(15 * time.Second)
	}
	identity := projectscm.Identity{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID, Name: s.Name}
	v := projectwindowsjob.Version{ConfigSHA256: q.ConfigSHA256, Health: prep.Health, Publication: projectpublish.WindowsReceipt{Binding: s.Binding, Source: projectfiles.Receipt{Input: projectfiles.Input{AttemptID: prep.Files.Binding.RequestID, ArtifactSHA256: prep.Files.ArtifactSHA256}, ManifestSHA256: strings.Repeat("e", 64), FileCount: 1, EntryCount: 1, ExpandedSize: 10}, ManifestSHA256: q.ManifestSHA256}}
	v.Spec = projectscm.Spec{Identity: identity, DisplayName: "Next Terminal " + s.Name, Executable: s.WrapperExecutable, Arguments: []string{"--service", identity.ServiceName(), "--config", s.PublicationRoot + `\` + s.Binding.Directory() + `\wrapper-` + prep.Files.Binding.RequestID + ".json", "--config-sha256", q.ConfigSHA256}, Account: s.Account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}
	req := projectwindowsjob.Request{Files: prep.Files, Desired: v}
	if req.Validate(s) != nil {
		t.Fatal("invalid execution fixture")
	}
	raw, _ := json.Marshal(req)
	sum := sha256.Sum256(raw)
	finished := prep.Files.IssuedAt.Add(500 * time.Millisecond)
	r := projectwindowsjob.Record{PreparationSHA256: prep.Query().RequestSHA256, Request: req, RequestSHA256: hex.EncodeToString(sum[:]), State: projectrunner.Succeeded, Reason: "healthy", Steps: []projectwindowsjob.Step{{Name: "install_candidate", State: "succeeded"}, {Name: "verify_identity", State: "succeeded"}, {Name: "start_candidate", State: "succeeded"}, {Name: "health_candidate", State: "succeeded"}}, Installed: &v, Current: &v, StartedAt: prep.Files.IssuedAt, FinishedAt: &finished}
	if kind == projectwindowsjob.ExecutionResolveStream {
		at := time.Now().UTC()
		r.State = projectrunner.Failed
		r.Reason = "interrupted_verified"
		r.FinishedAt = &at
		r.Resolution = &projectwindowsjob.Resolution{At: at, State: "running", ProcessID: 42, Health: "healthy"}
	}
	return c, m, r
}
func TestWindowsExecutionStreamOptInAndReceipt(t *testing.T) {
	for _, kind := range []string{"execute", "status", "resolve", "disabled", "epoch", "scope", "replay", "tamper-result", "early-resolve", "platform"} {
		t.Run(kind, func(t *testing.T) {
			operation := projectwindowsjob.ExecutionStream
			if kind == "status" {
				operation = projectwindowsjob.ExecutionStatusStream
			}
			if kind == "resolve" {
				operation = projectwindowsjob.ExecutionResolveStream
			}
			c, m, r := windowsExecutionFixture(t, operation)
			attempts := &probeAttempts{seen: map[string]time.Time{}}
			switch kind {
			case "disabled":
				c.WindowsServiceUnits[0].AllowServiceExecution = false
			case "epoch":
				m.ConnectionEpoch++
			case "scope":
				m.ScopeSHA256 = strings.Repeat("f", 64)
			case "replay":
				attempts.claim(m.QueryID, m.Deadline, time.Now().UTC())
			case "tamper-result":
				r.PreparationSHA256 = strings.Repeat("f", 64)
			case "early-resolve":
				m.Type = projectwindowsjob.ExecutionResolveStream
				m.Deadline = m.IssuedAt.Add(15 * time.Second)
			case "platform":
				m.Request.Preparation.Files.Platform.Architecture = "arm64"
			}
			raw, _ := json.Marshal(m)
			client, server := preparationStreams(t)
			done := make(chan struct{})
			var calls atomic.Int32
			fake := func(ctx context.Context, u WindowsServiceUnit, q projectwindowsjob.ExecutionMessage, guard func(context.Context) error) (projectwindowsjob.Record, error) {
				calls.Add(1)
				if !u.AllowServiceExecution || q.Request != m.Request {
					return projectwindowsjob.Record{}, projectrunner.ErrDenied
				}
				if err := guard(ctx); err != nil {
					return projectwindowsjob.Record{}, err
				}
				return r, nil
			}
			go func() {
				defer close(done)
				defer server.Close()
				serveWindowsExecutionWith(context.Background(), server, 3, c, attempts, raw, projectrunner.Platform{OS: "windows", Architecture: "amd64"}, fake)
			}()
			response, err := projectrunner.ReadProbeFrame(client)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("execution stream did not release slot")
			}
			if kind == "execute" || kind == "status" || kind == "resolve" {
				if err != nil || calls.Load() != 1 {
					t.Fatal(err, calls.Load())
				}
				if _, err = projectwindowsjob.DecodeExecutionReceipt(response, c.WindowsServiceUnits[0].Scope, m); err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil {
					t.Fatal("invalid execution accepted")
				}
				if kind != "tamper-result" && calls.Load() != 0 {
					t.Fatal("unapproved request reached service driver")
				}
			}
		})
	}
}
func TestWindowsExecutionStreamCancellation(t *testing.T) {
	for _, kind := range []string{"disconnect", "extra", "parent"} {
		t.Run(kind, func(t *testing.T) {
			c, m, _ := windowsExecutionFixture(t, projectwindowsjob.ExecutionStream)
			raw, _ := json.Marshal(m)
			client, server := preparationStreams(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan struct{})
			done := make(chan struct{})
			fake := func(ctx context.Context, _ WindowsServiceUnit, _ projectwindowsjob.ExecutionMessage, guard func(context.Context) error) (projectwindowsjob.Record, error) {
				close(entered)
				<-ctx.Done()
				return projectwindowsjob.Record{}, guard(ctx)
			}
			go func() {
				defer close(done)
				defer server.Close()
				serveWindowsExecutionWith(ctx, server, 3, c, &probeAttempts{seen: map[string]time.Time{}}, raw, m.Request.Preparation.Files.Platform, fake)
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("execution not started")
			}
			switch kind {
			case "disconnect":
				client.Close()
			case "extra":
				client.Write([]byte{1})
			case "parent":
				cancel()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation did not reach driver")
			}
		})
	}
}
