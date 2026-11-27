package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"log/slog"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

type windowsExecutionFunc func(context.Context, WindowsServiceUnit, projectwindowsjob.ExecutionMessage, func(context.Context) error) (projectwindowsjob.Record, error)

func executeWindowsUnit(ctx context.Context, u WindowsServiceUnit, m projectwindowsjob.ExecutionMessage, guard func(context.Context) error) (projectwindowsjob.Record, error) {
	root, err := os.OpenRoot(u.Root)
	if err != nil {
		return projectwindowsjob.Record{}, err
	}
	defer root.Close()
	switch m.Type {
	case projectwindowsjob.OperationStream, projectwindowsjob.OperationResolveStream:
		return projectwindowsjob.Operate(ctx, root, u.Scope, m, guard)
	case projectwindowsjob.ExecutionStream:
		return projectwindowsjob.ExecutePrepared(ctx, root, u.Scope, m.Request, guard)
	case projectwindowsjob.OutputStream:
		return projectwindowsjob.ReadOutput(ctx, root, u.Scope, m.Request, guard)
	case projectwindowsjob.ExecutionRuntimeStream:
		return projectwindowsjob.ObserveRuntime(ctx, root, u.Scope, m.Request, guard)
	case projectwindowsjob.ExecutionStatusStream:
		return projectwindowsjob.InspectPreparedExecution(ctx, root, u.Scope, m.Request, guard)
	case projectwindowsjob.ExecutionResolveStream:
		return projectwindowsjob.ResolvePreparedExecution(ctx, root, u.Scope, m.Request, guard)
	default:
		return projectwindowsjob.Record{}, projectrunner.ErrDenied
	}
}
func serveWindowsExecution(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	serveWindowsExecutionWith(ctx, stream, epoch, c, attempts, raw, projectrunner.LocalPlatform(), executeWindowsUnit)
}
func serveWindowsExecutionWith(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte, platform projectrunner.Platform, execute windowsExecutionFunc) {
	m, err := projectwindowsjob.DecodeExecutionMessage(raw)
	if err != nil || m.ConnectionEpoch != epoch || m.Fresh(time.Now().UTC()) != nil || c.validateWindowsServiceUnitsFor(platform.OS) != nil || m.Request.Preparation.Files.Platform != platform {
		return
	}
	var unit WindowsServiceUnit
	for _, u := range c.WindowsServiceUnits {
		if u.AllowServiceExecution && u.Scope.Owner.UnitID == m.Request.Preparation.Files.UnitID && u.Scope.Owner.ProjectID == m.Request.Preparation.Files.Binding.ProjectID {
			unit = u
			break
		}
	}
	digest, err := unit.Scope.Digest()
	if err != nil || digest != m.ScopeSHA256 || m.Request.Validate(unit.Scope) != nil || !attempts.claim(m.QueryID, m.Deadline, time.Now().UTC()) {
		return
	}
	if !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, m.Deadline)
	defer cancel()
	_ = stream.SetDeadline(m.Deadline)
	stop := context.AfterFunc(life, func() { _ = stream.SetDeadline(time.Now()); stream.Close() })
	defer stop()
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return m.Fresh(time.Now().UTC())
	}
	done := make(chan struct{})
	go func() { defer close(done); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	defer func() { _ = stream.SetReadDeadline(time.Now()); stream.Close(); <-done }()
	if guard(life) != nil {
		return
	}
	record, err := execute(life, unit, m, guard)
	if err == nil {
		err = guard(life)
	}
	slog.Debug("Windows Agent release stage", "runId", m.Request.Preparation.Files.Binding.RunID, "stage", m.Type, "result", projectwindowsjob.DiagnosticClass(err))
	if err != nil {
		return
	}
	receipt, err := projectwindowsjob.NewExecutionReceipt(unit.Scope, m, record, time.Now().UTC())
	if err != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, receipt)
}
