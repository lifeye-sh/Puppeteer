package agent

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"sync"
	"time"
)

// This bounded cache only prevents replays on this live connection. It is not a
// durable execution lock and must never be reused for side-effecting operations.
type probeAttempts struct {
	mu           sync.Mutex
	seen         map[string]time.Time
	filesRunning int
}

func (p *probeAttempts) claim(id string, deadline, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, until := range p.seen {
		if !now.Before(until) {
			delete(p.seen, key)
		}
	}
	if _, ok := p.seen[id]; ok || len(p.seen) >= 128 {
		return false
	}
	p.seen[id] = deadline
	return true
}
func validProbeAsset(id string) bool {
	v, e := uuid.Parse(id)
	return e == nil && v != uuid.Nil && v.String() == id
}
func serveAgentStream(ctx context.Context, stream *yamux.Stream, epoch int64, scope connectivity.NetworkScope, l *leases, c Config, attempts *probeAttempts) {
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return
	}
	var header struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return
	}
	if header.Type == "project.windows-container.v1" {
		serveWindowsContainer(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == "dial" {
		serveDial(ctx, stream, epoch, scope, l, raw)
		return
	}
	if header.Type == "project.host-preparation.v1" {
		serveHostPreparation(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectrunner.FileStream {
		serveFileStream(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.Stream {
		serveServiceStream(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectwindowsjob.PreparationStream {
		serveWindowsPreparation(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectwindowsjob.ExecutionStream || header.Type == projectwindowsjob.ExecutionStatusStream || header.Type == projectwindowsjob.ExecutionResolveStream || header.Type == projectwindowsjob.ExecutionRuntimeStream || header.Type == projectwindowsjob.OperationStream || header.Type == projectwindowsjob.OperationResolveStream || header.Type == projectwindowsjob.OutputStream {
		serveWindowsExecution(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectwindowsjob.PreparationStatusStream || header.Type == projectwindowsjob.PreparationAbandonStream {
		serveWindowsPreparationControl(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.PreflightStream {
		serveServicePreflight(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.OperationStream || header.Type == projectservicejob.OperationStatusStream || header.Type == projectservicejob.OperationResolveStream {
		serveServiceOperation(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.RuntimeStream {
		serveServiceRuntime(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.LogsStream {
		serveServiceLogs(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectservicejob.StatusStream {
		serveServiceStatus(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectrunner.FileOperationStream || header.Type == projectrunner.FileOperationResolveStream {
		serveFileOperation(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type == projectrunner.FileRuntimeStream || header.Type == projectrunner.FileStatusStream || header.Type == projectrunner.FileReconcileStream {
		serveFileStatus(ctx, stream, epoch, c, attempts, raw)
		return
	}
	if header.Type != projectrunner.ProbeStream || !validProbeAsset(c.ProbeAssetID) {
		return
	}
	message, err := projectrunner.DecodeProbeMessage(raw)
	if err != nil || message.ConnectionEpoch != epoch {
		return
	}
	receipt, err := executeProbe(ctx, c, message.Request, attempts)
	if err == nil {
		_ = stream.SetWriteDeadline(message.Request.Deadline)
		_ = projectrunner.WriteProbeFrame(stream, receipt)
	}
}
func executeProbe(ctx context.Context, c Config, q projectrunner.Request, attempts *probeAttempts) (projectrunner.Receipt, error) {
	if !validProbeAsset(c.ProbeAssetID) || q.Binding.TargetID != c.ProbeAssetID || q.Binding.RunnerID != c.AgentID {
		return projectrunner.Receipt{}, projectrunner.ErrDenied
	}
	digest, err := q.Digest()
	if err != nil {
		return projectrunner.Receipt{}, err
	}
	cap := projectrunner.Capability{Protocol: projectrunner.Protocol, RunnerID: c.AgentID, Platform: projectrunner.LocalPlatform(), Operations: []string{projectrunner.ProbeHost}}
	g := projectrunner.Grant{Binding: q.Binding, RequestSHA256: digest, Operation: projectrunner.ProbeHost, Platform: cap.Platform, ExpiresAt: q.Deadline}
	now := time.Now().UTC()
	if err = q.Authorize(now, g, cap); err != nil {
		return projectrunner.Receipt{}, err
	}
	if !attempts.claim(q.Binding.RequestID, q.Deadline, now) {
		return projectrunner.Receipt{}, projectrunner.ErrDenied
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	evidence, err := projectrunner.CollectHost(life)
	out := projectrunner.Receipt{Binding: q.Binding, RequestSHA256: digest, StartedAt: now, FinishedAt: time.Now().UTC(), State: projectrunner.Succeeded, Evidence: &evidence}
	if err != nil {
		out.State = projectrunner.Failed
		out.Evidence = nil
		out.FailureCode = "probe_failed"
	}
	if life.Err() != nil {
		return projectrunner.Receipt{}, life.Err()
	}
	if err = out.Validate(q); err != nil {
		return projectrunner.Receipt{}, err
	}
	return out, nil
}
