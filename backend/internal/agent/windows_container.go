package agent

import (
	"context"
	"encoding/json"
	"github.com/hashicorp/yamux"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/wincontainer"
	"strings"
	"time"
)

type WindowsContainerUnit struct {
	Scope        wincontainer.Scope `json:"scope"`
	DockerBinary string             `json:"dockerBinary"`
	DockerConfig string             `json:"dockerConfig"`
}

func localContainerPath(path string) bool {
	return filepath.IsAbs(path) && len(filepath.VolumeName(path)) == 2 && filepath.Clean(path) == path && !strings.ContainsAny(path[2:], ":\r\n\x00")
}

func (c Config) containerScopes() ([]wincontainer.Scope, error) {
	scopes := []wincontainer.Scope{}
	seen := map[string]bool{}
	for _, unit := range c.WindowsContainerUnits {
		if len(scopes) >= 16 || projectrunner.LocalPlatform().OS != "windows" || projectrunner.LocalPlatform().Architecture != "amd64" || !validProbeAsset(c.ProbeAssetID) || !unit.Scope.Valid() || !localContainerPath(unit.DockerBinary) || !strings.EqualFold(filepath.Base(unit.DockerBinary), "docker.exe") || !localContainerPath(unit.DockerConfig) || seen[unit.Scope.UnitID] {
			return nil, wincontainer.ErrInvalid
		}
		seen[unit.Scope.UnitID] = true
		scopes = append(scopes, unit.Scope)
	}
	return scopes, nil
}
func serveWindowsContainer(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	var m wincontainer.Message
	if json.Unmarshal(raw, &m) != nil || !m.Valid(time.Now()) || m.Epoch != epoch || m.AgentID != c.AgentID || m.AssetID != c.ProbeAssetID {
		return
	}
	if _, e := c.containerScopes(); e != nil {
		return
	}
	for _, u := range c.WindowsContainerUnits {
		if u.Scope != m.Scope {
			continue
		}
		if !attempts.claim(m.QueryID, m.Deadline, time.Now()) || !attempts.claimFile() {
			return
		}
		defer attempts.releaseFile()
		life, done := context.WithDeadline(ctx, m.Deadline)
		defer done()
		_ = stream.SetDeadline(m.Deadline)
		closed := make(chan struct{})
		go func() { defer close(closed); var b [1]byte; _, _ = stream.Read(b[:]); done() }()
		defer func() { _ = stream.Close(); <-closed }()
		gate, err := lockContainerUnit(u.Scope.UnitID)
		if err != nil {
			return
		}
		defer gate()
		host, err := containerHost()
		if err != nil {
			return
		}
		engine := projectcompose.Client{Binary: u.DockerBinary, Endpoint: "npipe:////./pipe/docker_engine", ConfigDirectory: u.DockerConfig, WorkDirectory: u.DockerConfig}
		r := wincontainer.Execute(life, engine, host, m)
		if life.Err() == nil {
			_ = projectrunner.WriteProbeFrame(stream, r)
		}
		return
	}
}
