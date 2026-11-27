package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func serveServiceStatus(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	q, e := projectservicejob.DecodeStatusQuery(raw)
	if e != nil || q.ConnectionEpoch != epoch || q.Fresh(time.Now().UTC()) != nil {
		return
	}
	unit, e := c.serviceUnit(q.Request)
	if e != nil {
		return
	}
	digest, e := unit.Scope.Digest()
	if e != nil || digest != q.ScopeSHA256 || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(q.Deadline)
	root, e := os.OpenRoot(unit.Root)
	if e != nil {
		return
	}
	defer root.Close()
	receipt, e := projectservicejob.Confirm(life, root, unit.Scope, q.Request)
	if e != nil || life.Err() != nil || q.Fresh(time.Now().UTC()) != nil {
		return
	}
	out := projectservicejob.StatusReceipt{QueryID: q.QueryID, ConnectionEpoch: epoch, ObservedAt: time.Now().UTC(), Receipt: receipt}
	if out.Validate(unit.Scope, q) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, out)
}
