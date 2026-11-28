package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"io"
	"log/slog"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

type windowsPrepareFunc func(context.Context, WindowsServiceUnit, projectwindowsjob.PrepareRequest, []byte, func(context.Context) error) (projectwindowsjob.PreparedReceipt, error)

func prepareWindowsUnit(ctx context.Context, u WindowsServiceUnit, q projectwindowsjob.PrepareRequest, data []byte, authorize func(context.Context) error) (projectwindowsjob.PreparedReceipt, error) {
	root, err := os.OpenRoot(u.Root)
	if err != nil {
		return projectwindowsjob.PreparedReceipt{}, err
	}
	defer root.Close()
	prepared, err := projectwindowsjob.Prepare(ctx, root, u.Scope, q, data, authorize)
	if err != nil {
		return projectwindowsjob.PreparedReceipt{}, err
	}
	status, err := projectwindowsjob.InspectPreparation(ctx, root, u.Scope, q.Query(), authorize)
	if err != nil {
		return projectwindowsjob.PreparedReceipt{}, err
	}
	return projectwindowsjob.NewPreparedReceipt(u.Scope, q, prepared, status)
}

func serveWindowsPreparation(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	serveWindowsPreparationWith(ctx, stream, epoch, c, attempts, raw, projectrunner.LocalPlatform(), prepareWindowsUnit)
}
func serveWindowsPreparationWith(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte, platform projectrunner.Platform, prepare windowsPrepareFunc) {
	m, err := projectwindowsjob.DecodePreparationMessage(raw)
	if err != nil || m.ConnectionEpoch != epoch || c.validateWindowsServiceUnitsFor(platform.OS) != nil {
		return
	}
	var unit WindowsServiceUnit
	for _, u := range c.WindowsServiceUnits {
		if u.Scope.Owner.UnitID == m.Files.UnitID && u.Scope.Owner.ProjectID == m.Files.Binding.ProjectID {
			unit = u
			break
		}
	}
	scope, err := unit.Scope.Digest()
	if err != nil || scope != m.ScopeSHA256 || m.Files.Binding.TargetID != c.ProbeAssetID || m.Files.Binding.RunnerID != c.AgentID || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	q := m.Files
	digest, err := q.Digest()
	if err != nil {
		return
	}
	grant := projectrunner.FileGrant{Binding: q.Binding, UnitID: q.UnitID, RequestSHA256: digest, Platform: platform, ExpiresAt: q.Deadline}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return q.Authorize(time.Now().UTC(), grant)
	}
	if guard(life) != nil {
		return
	}
	_ = stream.SetDeadline(q.Deadline)
	stop := context.AfterFunc(life, func() { _ = stream.SetDeadline(time.Now()); stream.Close() })
	defer stop()
	data := make([]byte, int(q.ArtifactSize))
	defer clear(data)
	if _, err = io.ReadFull(stream, data); err != nil {
		return
	}
	program := make([]byte, int(m.ProgramSize))
	defer clear(program)
	if _, err = io.ReadFull(stream, program); err != nil {
		return
	}
	request, err := m.Request(unit.Scope, program)
	if err != nil || guard(life) != nil {
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	// yamux Close sends FIN but does not necessarily unblock a concurrent Read
	// until the peer closes its half. Do not retain a deployment slot for that.
	defer func() { _ = stream.SetReadDeadline(time.Now()); stream.Close(); <-done }()
	receipt, err := prepare(life, unit, request, data, guard)
	if err == nil {
		err = guard(life)
	}
	if err == nil {
		err = receipt.Validate(unit.Scope, request)
	}
	slog.Debug("Windows Agent release stage", "runId", q.Binding.RunID, "stage", "prepare_receipt", "result", projectwindowsjob.DiagnosticClass(err))
	if err != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, receipt)
}
