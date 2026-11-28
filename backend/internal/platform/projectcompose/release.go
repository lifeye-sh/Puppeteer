package projectcompose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectprocess"
)

const ManifestName = "compose-release.json"
const MaxManifestSize = 256 << 10

func (c Client) ValidLocalLinux() bool {
	socket, ok := strings.CutPrefix(c.Endpoint, "unix://")
	if !ok || !filepath.IsAbs(socket) || !c.valid() {
		return false
	}
	for _, p := range []string{socket, c.Binary, c.WorkDirectory, c.ConfigDirectory} {
		if filepath.Clean(p) != p || p == "/" {
			return false
		}
	}
	return true
}

// ConfigFromManifest only accepts the typed, plan-bound document. The raw file
// is never passed to the Docker CLI.
func ConfigFromManifest(reader io.Reader, id Identity, arch, hash string) (Config, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, MaxManifestSize+1))
	if err != nil {
		return Config{}, err
	}
	if len(raw) > MaxManifestSize {
		return Config{}, ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var c Config
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
		return Config{}, ErrInvalid
	}
	d, err := Render(id, arch, c)
	if err != nil || d.SHA256 != hash {
		return Config{}, ErrConflict
	}
	return c, nil
}

func ArchiveConfig(ctx context.Context, data []byte, id Identity, arch, hash string) (Config, error) {
	var cfg Config
	_, err := artifactzip.Walk(ctx, data, func(e artifactzip.Entry, r io.Reader) error {
		if e.Path != ManifestName {
			return nil
		}
		if e.Directory || e.Size > MaxManifestSize {
			return ErrInvalid
		}
		var err error
		cfg, err = ConfigFromManifest(r, id, arch, hash)
		return err
	})
	if err != nil {
		return Config{}, err
	}
	if cfg.Services == nil {
		return Config{}, ErrInvalid
	}
	return cfg, nil
}

func ownsProbe(service Service, h projectprocess.Health) bool {
	for _, p := range service.Ports {
		if p.Protocol == "tcp" && p.Published == h.Port && (p.HostIP == "127.0.0.1" || p.HostIP == "0.0.0.0") {
			return true
		}
	}
	return false
}

func HealthPortAllowed(c Config, h projectprocess.Health) bool {
	if h.Kind == "none" {
		return h == (projectprocess.Health{Kind: "none"})
	}
	if h.Validate() != nil {
		return false
	}
	for _, service := range c.Services {
		if ownsProbe(service, h) {
			return true
		}
	}
	return false
}

var ErrUnhealthy = errors.New("owned Compose application failed its health check")

func (c Client) VerifyAbsent(ctx context.Context, id Identity, arch string, cfg Config) error {
	d, err := Render(id, arch, cfg)
	if err != nil {
		return err
	}
	_, err = c.inspect(ctx, d, cfg, true)
	return err
}

func applicationFailed(status Status, cfg Config) bool {
	if len(status.Containers) != len(cfg.Services) {
		return false
	}
	for _, c := range status.Containers {
		if c.State.Status == "exited" || c.State.Status == "dead" || c.State.Health != nil && c.State.Health.Status == "unhealthy" {
			return true
		}
	}
	return false
}

func (c Client) VerifyReady(ctx context.Context, id Identity, arch string, cfg Config, h projectprocess.Health) error {
	if !HealthPortAllowed(cfg, h) {
		return ErrInvalid
	}
	var probeErr error
	if h.Kind != "none" {
		probeErr = projectprocess.WaitHealthy(ctx, h)
		if probeErr != nil && !errors.Is(probeErr, projectprocess.ErrHealth) {
			return probeErr
		}
	}
	status, err := c.Inspect(ctx, id, arch, cfg)
	if err != nil {
		return err
	}
	if len(status.Containers) != len(cfg.Services) {
		return ErrUncertain
	}
	if applicationFailed(status, cfg) || probeErr != nil {
		return ErrUnhealthy
	}
	for _, container := range status.Containers {
		if !container.State.Running || container.State.Health != nil && container.State.Health.Status != "healthy" {
			return ErrUncertain
		}
		if container.State.Health == nil {
			probed := false
			for _, s := range cfg.Services {
				if s.Name == container.Config.Labels["com.docker.compose.service"] && h.Kind != "none" && ownsProbe(s, h) {
					probed = true
					break
				}
			}
			if !probed {
				return ErrUncertain
			}
		}
	}
	return nil
}

type portBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string
}

func portsMatch(service Service, actual map[string][]portBinding) bool {
	expected := map[string]map[portBinding]bool{}
	for _, p := range service.Ports {
		target := strconv.Itoa(p.Target) + "/" + p.Protocol
		if expected[target] == nil {
			expected[target] = map[portBinding]bool{}
		}
		expected[target][portBinding{p.HostIP, strconv.Itoa(p.Published)}] = true
	}
	for target, bindings := range actual {
		for _, binding := range bindings {
			if !expected[target][binding] {
				return false
			}
			delete(expected[target], binding)
		}
	}
	for _, remaining := range expected {
		if len(remaining) > 0 {
			return false
		}
	}
	return true
}
