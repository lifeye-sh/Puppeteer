package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
	"puppeteer/backend/internal/platform/projecthostprep"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (c Config) validateHostPreparations() error {
	if len(c.HostPreparations) > 16 || len(c.HostPreparations) > 0 && (!validProbeAsset(c.AgentID) || !validProbeAsset(c.ProbeAssetID)) {
		return projecthostprep.ErrInvalid
	}
	seen := map[string]bool{}
	var deployments []string
	for _, u := range c.FileUnits {
		deployments = append(deployments, u.Root)
		if u.IIS != nil {
			deployments = append(deployments, u.IIS.Site.PhysicalPath)
		}
	}
	for _, u := range c.ServiceUnits {
		deployments = append(deployments, u.Root, u.Scope.PublicationParent)
	}
	for _, u := range c.WindowsServiceUnits {
		deployments = append(deployments, u.Root, u.Scope.PublicationRoot)
	}
	for _, l := range c.HostPreparations {
		k := l.Scope.Digest()
		if !l.Valid(runtime.GOOS) || seen[k] {
			return projecthostprep.ErrInvalid
		}
		seen[k] = true
		for _, d := range deployments {
			if d == "" {
				continue
			}
			inside := func(a, b string) bool {
				rel, e := filepath.Rel(a, b)
				return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
			}
			if inside(l.Directory, d) || inside(d, l.Directory) {
				return projecthostprep.ErrInvalid
			}
		}
	}
	return nil
}
func serveHostPreparation(ctx context.Context, s *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	var m projecthostprep.Message
	if json.Unmarshal(raw, &m) != nil || m.Epoch != epoch || !m.Valid(runtime.GOOS, time.Now().UTC()) || m.AgentID != c.AgentID || m.AssetID != c.ProbeAssetID || !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	for _, l := range c.HostPreparations {
		if l.Scope != m.Scope {
			continue
		}
		life, done := context.WithDeadline(ctx, m.Deadline)
		defer done()
		s.SetDeadline(m.Deadline)
		// The controller keeps the request stream open until its result. A close
		// on revocation must cancel active package management, even mid-command.
		go func() { var b [1]byte; s.Read(b[:]); done() }()
		r, e := projecthostprep.Execute(life, l, m, runtime.GOOS)
		if e == nil && life.Err() == nil && r.Valid(m) {
			projectrunner.WriteProbeFrame(s, r)
		}
		return
	}
}
