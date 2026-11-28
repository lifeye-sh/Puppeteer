package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"os"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiisjob"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

func serveFileStatus(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	q, err := projectrunner.DecodeFileStatusQuery(raw)
	if err != nil || q.ConnectionEpoch != epoch || q.Fresh(time.Now().UTC()) != nil {
		return
	}
	unit, owner, err := c.fileUnit(q.Request)
	if err != nil || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(q.Deadline)
	root, err := os.OpenRoot(unit.Root)
	if err != nil {
		return
	}
	defer root.Close()
	var receipt projectrunner.FileReceipt
	state := ""
	if q.Type == projectrunner.FileRuntimeStream {
		if unit.IIS != nil {
			receipt, state, err = projectiisjob.InspectRuntime(life, root, owner, *unit.IIS, q.Request)
		} else if unit.Compose != nil {
			receipt, state, err = projectfilejob.InspectComposeRuntime(life, root, owner, q.Request, unit.Compose)
		} else {
			return
		}
	} else if unit.IIS != nil {
		receipt, err = projectiisjob.Confirm(life, root, owner, *unit.IIS, q.Request, q.Type == projectrunner.FileReconcileStream)
	} else if q.Request.Compose != nil {
		receipt, err = projectfilejob.ConfirmCompose(life, root, owner, q.Request, unit.Compose, q.Type == projectrunner.FileReconcileStream)
	} else if q.Type == projectrunner.FileReconcileStream {
		receipt, err = projectfilejob.ConfirmApplied(life, root, owner, q.Request)
	} else {
		receipt, err = projectfilejob.Confirm(life, root, owner, q.Request)
	}
	if err != nil || life.Err() != nil || q.Fresh(time.Now().UTC()) != nil {
		return
	}
	out := projectrunner.FileStatusReceipt{RuntimeState: state, QueryID: q.QueryID, ConnectionEpoch: epoch, ObservedAt: time.Now().UTC(), Receipt: receipt}
	if out.Validate(q) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, out)
}
