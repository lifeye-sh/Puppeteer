package projectcompose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectprocess"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	ErrConflict    = errors.New("Compose resources have another owner or definition")
	ErrUncertain   = errors.New("Compose mutation outcome requires inspection")
	ErrUnavailable = errors.New("Docker daemon or immutable image unavailable")
)

// Client configuration is supplied by the trusted runner installer, never by a
// deployment request. Binary/config/work directories and the daemon are trusted.
// The caller must hold a durable per-unit operation lock across all calls.
type Client struct {
	Binary          string
	Endpoint        string
	ConfigDirectory string
	WorkDirectory   string
}

type Container struct {
	ID     string `json:"Id"`
	Name   string
	Config struct {
		Image  string
		User   string
		Cmd    []string
		Labels map[string]string
	}
	HostConfig struct {
		PortBindings   map[string][]portBinding
		Privileged     bool
		ReadonlyRootfs bool
		NetworkMode    string
		Binds          []string
		CapAdd         []string
		CapDrop        []string
		Devices        []json.RawMessage
		SecurityOpt    []string
		Memory         int64
		NanoCPUs       int64
		PidsLimit      int64
	}
	State struct {
		StartedAt time.Time
		Status    string
		Running   bool
		ExitCode  int
		Health    *struct{ Status string }
	}
}
type Status struct{ Containers []Container }

type outputBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *outputBuffer) Write(p []byte) (int, error) {
	n := len(p)
	left := (4 << 20) - b.Len()
	if len(p) > left {
		p = p[:left]
		b.overflow = true
	}
	b.Buffer.Write(p)
	return n, nil
}

func (c Client) valid() bool {
	return filepath.IsAbs(c.Binary) && filepath.IsAbs(c.ConfigDirectory) && filepath.IsAbs(c.WorkDirectory) &&
		(strings.HasPrefix(c.Endpoint, "unix:///") || strings.HasPrefix(c.Endpoint, "npipe:////./pipe/")) &&
		!strings.ContainsAny(c.Endpoint, "\r\n\x00")
}
func (c Client) command(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	if !c.valid() {
		return nil, ErrInvalid
	}
	call, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	base := []string{"--host", c.Endpoint, "--config", c.ConfigDirectory}
	cmd := exec.CommandContext(call, c.Binary, append(base, args...)...)
	cmd.Dir = c.WorkDirectory
	// Exclude DOCKER_*, COMPOSE_* and shell startup variables from the process.
	cmd.Env = []string{"PATH=" + filepath.Dir(c.Binary), "LANG=C", "LC_ALL=C"}
	for _, key := range []string{"SystemRoot", "WINDIR", "ProgramData", "ProgramFiles", "ProgramW6432", "TEMP", "TMP"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = io.Discard
	var output outputBuffer
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if call.Err() != nil {
		return nil, call.Err()
	}
	if output.overflow {
		return nil, ErrConflict
	}
	return output.Bytes(), err
}
func (c Client) compose(ctx context.Context, d Definition, args ...string) ([]byte, error) {
	base := []string{"compose", "--project-name", d.ProjectName, "--project-directory", c.WorkDirectory, "--env-file", os.DevNull, "-f", "-"}
	return c.command(ctx, d.Content, append(base, args...)...)
}
func labelsMatch(labels map[string]string, d Definition) bool {
	return labels["io.next-terminal.project"] == d.Identity.ProjectID && labels["io.next-terminal.unit"] == d.Identity.UnitID && labels["io.next-terminal.definition"] == d.LabelSHA256
}
func (c Client) network(ctx context.Context, d Definition, empty bool) error {
	raw, err := c.command(ctx, nil, "network", "ls", "--filter", "name=^"+d.ProjectName+"_default$", "--format", "{{.ID}}")
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	ids := strings.Fields(string(raw))
	if len(ids) == 0 {
		return nil
	}
	if empty || len(ids) != 1 {
		return ErrConflict
	}
	raw, err = c.command(ctx, nil, "network", "inspect", ids[0])
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	var rows []struct {
		Name   string
		Labels map[string]string
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || rows[0].Name != d.ProjectName+"_default" || rows[0].Labels["com.docker.compose.project"] != d.ProjectName || rows[0].Labels["io.next-terminal.project"] != d.Identity.ProjectID || rows[0].Labels["io.next-terminal.unit"] != d.Identity.UnitID {
		return ErrConflict
	}
	return nil
}
func (c Client) inspect(ctx context.Context, d Definition, cfg Config, empty bool) (Status, error) {
	out := Status{Containers: []Container{}}
	raw, err := c.command(ctx, nil, "ps", "--all", "--no-trunc", "--filter", "label=com.docker.compose.project="+d.ProjectName, "--format", "{{.ID}}")
	if err != nil {
		return out, errors.Join(ErrUnavailable, err)
	}
	ids := strings.Fields(string(raw))
	if len(ids) > 16 || empty && len(ids) > 0 {
		return out, ErrConflict
	}
	if err = c.network(ctx, d, empty); err != nil {
		return out, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	raw, err = c.command(ctx, nil, append([]string{"container", "inspect"}, ids...)...)
	if err != nil {
		return out, errors.Join(ErrUnavailable, err)
	}
	if json.Unmarshal(raw, &out.Containers) != nil || len(out.Containers) != len(ids) {
		return Status{}, ErrConflict
	}
	return verifyContainers(d, cfg, out)
}

func verifyContainers(d Definition, cfg Config, out Status) (Status, error) {
	expected := map[string]Service{}
	seen := map[string]bool{}
	for _, s := range cfg.Services {
		expected[s.Name] = s
	}
	for _, container := range out.Containers {
		labels := container.Config.Labels
		name := labels["com.docker.compose.service"]
		s, ok := expected[name]
		h := container.HostConfig
		if !ok || seen[name] || !labelsMatch(labels, d) || labels["com.docker.compose.project"] != d.ProjectName || labels["com.docker.compose.oneoff"] != "False" ||
			container.Config.Image != s.Image || container.Config.User != fmtUser(s.UID, s.GID) || !portsMatch(s, h.PortBindings) || h.Privileged || !h.ReadonlyRootfs || h.NetworkMode != d.ProjectName+"_default" ||
			len(h.Binds) != 0 || len(h.CapAdd) != 0 || len(h.Devices) != 0 || len(h.CapDrop) != 1 || h.CapDrop[0] != "ALL" || len(h.SecurityOpt) != 1 || h.SecurityOpt[0] != "no-new-privileges:true" ||
			h.Memory != int64(s.MemoryMiB)<<20 || h.NanoCPUs != int64(s.CPUPercent)*10000000 || h.PidsLimit != int64(s.PIDs) {
			return Status{}, ErrConflict
		}
		if len(s.Command) > 0 && !equalArgs(container.Config.Cmd, s.Command) {
			return Status{}, ErrConflict
		}
		seen[name] = true
	}
	sort.Slice(out.Containers, func(i, j int) bool { return out.Containers[i].ID < out.Containers[j].ID })
	return out, nil
}
func equalArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Inspect verifies ownership/configuration; it does not infer application health.
func (c Client) Inspect(ctx context.Context, id Identity, architecture string, cfg Config) (Status, error) {
	d, err := Render(id, architecture, cfg)
	if err != nil {
		return Status{}, err
	}
	return c.inspect(ctx, d, cfg, false)
}

func (c Client) images(ctx context.Context, architecture string, cfg Config, health *projectprocess.Health) error {
	raw, err := c.command(ctx, nil, "info", "--format", "{{.OSType}}")
	if err != nil || strings.TrimSpace(string(raw)) != "linux" {
		return errors.Join(ErrUnavailable, err)
	}
	for _, s := range cfg.Services {
		raw, err = c.command(ctx, nil, "image", "inspect", s.Image)
		if err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		var images []struct {
			Os           string
			Architecture string
			Config       struct {
				Volumes     map[string]json.RawMessage
				Healthcheck struct{ Test []string }
			}
		}
		if json.Unmarshal(raw, &images) != nil || len(images) != 1 || images[0].Os != "linux" || images[0].Architecture != architecture || len(images[0].Config.Volumes) != 0 {
			return ErrConflict
		}
		if health != nil && !ownsProbe(s, *health) {
			test := images[0].Config.Healthcheck.Test
			if len(test) < 2 || (test[0] != "CMD" && test[0] != "CMD-SHELL") {
				return ErrInvalid
			}
		}
	}
	return nil
}

// Preflight checks that every service has a health signal before changing the
// release directory or requesting a Docker mutation.
func (c Client) Preflight(ctx context.Context, arch string, cfg Config, h projectprocess.Health) error {
	if !HealthPortAllowed(cfg, h) {
		return ErrInvalid
	}
	return c.images(ctx, arch, cfg, &h)
}

// Apply requires cached digest-pinned images. The build/import layer is
// responsible for authenticated pulls. Previous is the trusted deployed config,
// not an instruction to adopt an arbitrary existing Compose project.
func (c Client) Apply(ctx context.Context, id Identity, architecture string, cfg Config, previous *Config) (Status, error) {
	d, err := Render(id, architecture, cfg)
	if err != nil {
		return Status{}, err
	}
	old := d
	oldConfig := cfg
	if previous != nil {
		old, err = Render(id, architecture, *previous)
		if err != nil {
			return Status{}, err
		}
		oldConfig = *previous
		// A service-set change needs explicit resource-retention orchestration.
		names := map[string]bool{}
		for _, s := range cfg.Services {
			names[s.Name] = true
		}
		if len(cfg.Services) != len(previous.Services) {
			return Status{}, ErrInvalid
		}
		for _, s := range previous.Services {
			if !names[s.Name] {
				return Status{}, ErrInvalid
			}
		}
	}
	if _, err = c.inspect(ctx, old, oldConfig, previous == nil); err != nil {
		return Status{}, err
	}
	if err = c.images(ctx, architecture, cfg, nil); err != nil {
		return Status{}, err
	}
	if _, err = c.compose(ctx, d, "config", "--quiet"); err != nil {
		return Status{}, errors.Join(ErrInvalid, err)
	}
	if _, err = c.compose(ctx, d, "up", "--detach", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120"); err != nil {
		// Only a complete, matching project and an observed application failure
		// qualify for compensation. A transport error or partial replacement does not.
		if ctx.Err() == nil {
			status, inspectErr := c.inspect(ctx, d, cfg, false)
			if inspectErr == nil && applicationFailed(status, cfg) {
				return status, errors.Join(ErrUncertain, ErrUnhealthy)
			}
		}
		return Status{}, errors.Join(ErrUncertain, err)
	}
	status, err := c.inspect(ctx, d, cfg, false)
	if err != nil {
		return Status{}, errors.Join(ErrUncertain, err)
	}
	if len(status.Containers) != len(cfg.Services) {
		return status, ErrUncertain
	}
	if applicationFailed(status, cfg) {
		return status, errors.Join(ErrUncertain, ErrUnhealthy)
	}
	for _, container := range status.Containers {
		if !container.State.Running || container.State.Health != nil && container.State.Health.Status != "healthy" {
			return status, ErrUncertain
		}
	}
	return status, nil
}

// Stop retains containers and network. Remove is explicit and never removes
// images, volumes, unrelated services or an unverified project.
func (c Client) Stop(ctx context.Context, id Identity, architecture string, cfg Config) (Status, error) {
	d, err := Render(id, architecture, cfg)
	if err != nil {
		return Status{}, err
	}
	if _, err = c.inspect(ctx, d, cfg, false); err != nil {
		return Status{}, err
	}
	if _, err = c.compose(ctx, d, "stop", "--timeout", strconv.Itoa(30)); err != nil {
		return Status{}, errors.Join(ErrUncertain, err)
	}
	out, err := c.inspect(ctx, d, cfg, false)
	if err != nil {
		return out, errors.Join(ErrUncertain, err)
	}
	for _, container := range out.Containers {
		if container.State.Running {
			return out, ErrUncertain
		}
	}
	return out, nil
}
func (c Client) Remove(ctx context.Context, id Identity, architecture string, cfg Config) error {
	d, err := Render(id, architecture, cfg)
	if err != nil {
		return err
	}
	if _, err = c.inspect(ctx, d, cfg, false); err != nil {
		return err
	}
	if _, err = c.compose(ctx, d, "down", "--timeout", "30"); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	if _, err = c.inspect(ctx, d, cfg, true); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}
