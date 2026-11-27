package agent

import (
	"context"
	"github.com/hashicorp/yamux"
	"io"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func serveServicePreflight(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	m, e := projectservicejob.DecodePreflightMessage(raw)
	if e != nil || m.ConnectionEpoch != epoch || m.Fresh(time.Now().UTC()) != nil {
		return
	}
	unit, e := c.serviceUnit(m.Request)
	if e != nil || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	life, cancel := context.WithDeadline(ctx, m.Request.Files.Deadline)
	defer cancel()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(m.Request.Files.Deadline)
	data := make([]byte, int(m.Request.Files.ArtifactSize))
	defer clear(data)
	if _, e = io.ReadFull(stream, data); e != nil {
		return
	}
	root, e := os.OpenRoot(unit.Root)
	if e != nil {
		return
	}
	defer root.Close()
	checks, e := projectservicejob.Preflight(life, root, unit.Scope, m.Request, data)
	if e != nil || m.Fresh(time.Now().UTC()) != nil {
		return
	}
	digest, _ := m.Request.Digest(unit.Scope)
	scope, _ := unit.Scope.Digest()
	out := projectservicejob.PreflightReceipt{Binding: m.Request.Files.Binding, RequestSHA256: digest, ScopeSHA256: scope, ConnectionEpoch: epoch, ObservedAt: time.Now().UTC(), Checks: checks, Ready: true}
	for _, check := range checks {
		out.Ready = out.Ready && check.Passed
	}
	if out.Validate(unit.Scope, m) != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, out)
}
