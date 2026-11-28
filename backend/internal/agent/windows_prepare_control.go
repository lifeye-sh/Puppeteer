package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

type windowsPreparationControlFunc func(context.Context, WindowsServiceUnit, projectwindowsjob.PreparationControl, func(context.Context) error) (projectwindowsjob.PreparationStatus, error)

func controlWindowsPreparation(ctx context.Context, u WindowsServiceUnit, q projectwindowsjob.PreparationControl, guard func(context.Context) error) (projectwindowsjob.PreparationStatus, error) {
	root, err := os.OpenRoot(u.Root)
	if err != nil {
		return projectwindowsjob.PreparationStatus{}, err
	}
	defer root.Close()
	if q.Type == projectwindowsjob.PreparationAbandonStream {
		return projectwindowsjob.AbandonPreparation(ctx, root, u.Scope, q.Query, guard)
	}
	return projectwindowsjob.InspectPreparation(ctx, root, u.Scope, q.Query, guard)
}
func serveWindowsPreparationControl(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	serveWindowsPreparationControlWith(ctx, stream, epoch, c, attempts, raw, projectrunner.LocalPlatform(), controlWindowsPreparation)
}
func serveWindowsPreparationControlWith(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte, platform projectrunner.Platform, control windowsPreparationControlFunc) {
	q, err := projectwindowsjob.DecodePreparationControl(raw)
	if err != nil || q.ConnectionEpoch != epoch || q.Fresh(time.Now().UTC()) != nil || c.validateWindowsServiceUnitsFor(platform.OS) != nil || q.Query.Files.Platform != platform {
		return
	}
	var unit WindowsServiceUnit
	for _, u := range c.WindowsServiceUnits {
		if u.Scope.Owner.UnitID == q.Query.Files.UnitID && u.Scope.Owner.ProjectID == q.Query.Files.Binding.ProjectID {
			unit = u
			break
		}
	}
	digest, err := unit.Scope.Digest()
	if err != nil || digest != q.ScopeSHA256 || q.Query.Validate(unit.Scope) != nil || !attempts.claim(q.QueryID, q.Deadline, time.Now().UTC()) {
		return
	}
	if !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	_ = stream.SetDeadline(q.Deadline)
	stop := context.AfterFunc(life, func() { _ = stream.SetDeadline(time.Now()); stream.Close() })
	defer stop()
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return q.Fresh(time.Now().UTC())
	}
	done := make(chan struct{})
	go func() { defer close(done); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	defer func() { _ = stream.SetReadDeadline(time.Now()); stream.Close(); <-done }()
	if guard(life) != nil {
		return
	}
	status, err := control(life, unit, q, guard)
	if err != nil || guard(life) != nil {
		return
	}
	r := projectwindowsjob.PreparationControlReceipt{Type: q.Type, QueryID: q.QueryID, ConnectionEpoch: epoch, ScopeSHA256: q.ScopeSHA256, ObservedAt: time.Now().UTC(), Status: status}
	if r.Validate(unit.Scope, q) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, r)
}
