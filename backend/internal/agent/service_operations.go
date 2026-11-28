package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func serveServiceOperation(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	var m projectservicejob.OperationMessage
	if projectrunner.DecodeBounded(raw, &m) != nil || m.ConnectionEpoch != epoch {
		return
	}
	unit, e := c.serviceUnit(m.Source)
	if e != nil || m.Fresh(unit.Scope, time.Now().UTC()) != nil || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, m.Deadline)
	defer cancel()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(m.Deadline)
	done := make(chan struct{})
	go func() { defer close(done); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	defer func() { stream.Close(); <-done }()
	root, e := os.OpenRoot(unit.Root)
	if e != nil {
		return
	}
	defer root.Close()
	var record projectservicejob.OperationRecord
	if m.Type == projectservicejob.OperationStream {
		record, e = projectservicejob.ExecuteOperation(life, root, unit.Scope, m.Request, func(c context.Context) error {
			if e := c.Err(); e != nil {
				return e
			}
			return m.Fresh(unit.Scope, time.Now().UTC())
		})
	} else if m.Type == projectservicejob.OperationResolveStream {
		record, e = projectservicejob.ResolveInterruptedOperation(life, root, unit.Scope, m.Request, func(c context.Context) error {
			if e := c.Err(); e != nil {
				return e
			}
			return m.Fresh(unit.Scope, time.Now().UTC())
		})
	} else {
		record, e = projectservicejob.ConfirmOperation(life, root, unit.Scope, m.Request)
	}
	if e != nil || life.Err() != nil || m.Fresh(unit.Scope, time.Now().UTC()) != nil {
		return
	}
	out := projectservicejob.OperationResponse{QueryID: m.QueryID, ConnectionEpoch: epoch, ObservedAt: time.Now().UTC(), Record: record}
	if out.Validate(unit.Scope, m) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, out)
}
