package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"os"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

func serveFileOperation(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	var m projectrunner.FileOperationMessage
	if projectrunner.DecodeBounded(raw, &m) != nil || m.ConnectionEpoch != epoch {
		return
	}
	unit, owner, e := c.fileUnit(m.Source)
	if e != nil || m.Fresh(time.Now().UTC()) != nil || !attempts.claimFile() {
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
	resolve := m.Type == projectrunner.FileOperationResolveStream
	var result projectrunner.FileOperationResult
	if unit.IIS != nil {
		result, e = runIISFileOperation(life, unit, m.Source, m.Operation, resolve)
	} else if unit.Compose != nil {
		root, err := os.OpenRoot(unit.Root)
		if err != nil {
			return
		}
		defer root.Close()
		result, e = projectfilejob.RunComposeOperation(life, root, owner, m.Source, m.Operation, unit.Compose, resolve)
	} else {
		return
	}
	if e != nil || life.Err() != nil || m.Fresh(time.Now().UTC()) != nil {
		return
	}
	out := projectrunner.FileOperationResponse{QueryID: m.QueryID, ConnectionEpoch: epoch, ObservedAt: time.Now().UTC(), Result: result}
	if out.Validate(m) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, out)
}
