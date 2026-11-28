package wincontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Engine interface {
	EngineCommand(context.Context, ...string) ([]byte, error)
}
type Host struct {
	Build       int
	Server      bool
	HyperVReady bool
}

var osVersion = regexp.MustCompile(`^10\.0\.(\d{4,6})\.(\d+)$`)

func Compatible(h Host, imageVersion, isolation string) bool {
	v := osVersion.FindStringSubmatch(imageVersion)
	if v == nil {
		return false
	}
	image, _ := strconv.Atoi(v[1])
	if !slices.Contains([]int{17763, 20348, 26100}, image) {
		return false
	}
	if h.Server {
		if !slices.Contains([]int{17763, 20348, 26100}, h.Build) {
			return false
		}
		if isolation == "hyperv" {
			return h.Build >= image
		}
		return isolation == "process" && (h.Build == image || h.Build == 26100 && image == 20348)
	}
	if h.Build < 22000 {
		return false
	}
	return (isolation == "hyperv" || isolation == "process") && (image == 20348 || h.Build >= 26100 && image == 26100 || isolation == "hyperv" && image == 17763)
}

type inspected struct {
	ID     string
	Name   string
	Config struct {
		Image  string
		Labels map[string]string
	}
	State struct {
		Running bool
		Health  *struct{ Status string }
	}
}

func name(m Message, run string) string { return "ntwc-" + m.Scope.UnitID + "-" + run }

const owner = "io.next-terminal."

func lookup(ctx context.Context, e Engine, m Message, run string) (*inspected, error) {
	if run == "" {
		return nil, nil
	}
	n := name(m, run)
	raw, err := e.EngineCommand(ctx, "container", "ls", "-a", "--no-trunc", "--filter", "name=^/"+n+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return nil, nil
	}
	if !hash.MatchString(id) {
		return nil, ErrInvalid
	}
	raw, err = e.EngineCommand(ctx, "container", "inspect", id)
	if err != nil {
		return nil, err
	}
	var rows []inspected
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return nil, ErrInvalid
	}
	r := rows[0]
	labels := r.Config.Labels
	if r.ID != id || strings.TrimPrefix(r.Name, "/") != n || labels[owner+"project"] != m.Scope.ProjectID || labels[owner+"unit"] != m.Scope.UnitID || labels[owner+"asset"] != m.AssetID || labels[owner+"run"] != run {
		return nil, ErrInvalid
	}
	return &r, nil
}
func healthy(r *inspected) bool {
	return r != nil && r.State.Running && r.State.Health != nil && r.State.Health.Status == "healthy"
}
func waitHealthy(ctx context.Context, e Engine, m Message, id string) bool {
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	for {
		r, err := lookup(ctx, e, m, id)
		if err != nil || r == nil || !r.State.Running || r.State.Health == nil || r.State.Health.Status == "unhealthy" {
			return false
		}
		if healthy(r) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-time.After(time.Second):
		}
	}
}
func imageCheck(ctx context.Context, e Engine, m Message, h Host) (string, string) {
	if m.Manifest.Isolation == "hyperv" && !h.HyperVReady {
		return "", "isolation_unavailable"
	}
	raw, err := e.EngineCommand(ctx, "version", "--format", "{{json .Server}}")
	var daemon struct{ Os, Arch string }
	if err != nil || json.Unmarshal(raw, &daemon) != nil || daemon.Os != "windows" || daemon.Arch != "amd64" {
		return "", "incompatible"
	}
	raw, err = e.EngineCommand(ctx, "image", "inspect", m.Manifest.Image)
	var rows []struct {
		Os, Architecture, OsVersion string
		RepoDigests                 []string
		Config                      struct{ Healthcheck *struct{ Test []string } }
	}
	if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return "", "image_unavailable"
	}
	i := rows[0]
	if !slices.Contains(i.RepoDigests, m.Manifest.Image) || i.Os != "windows" || i.Architecture != "amd64" || i.Config.Healthcheck == nil || len(i.Config.Healthcheck.Test) < 2 || !slices.Contains([]string{"CMD", "CMD-SHELL"}, i.Config.Healthcheck.Test[0]) || !Compatible(h, i.OsVersion, m.Manifest.Isolation) {
		return i.OsVersion, "incompatible"
	}
	return i.OsVersion, ""
}
func volume(ctx context.Context, e Engine, m Message) (string, error) {
	n := "ntwc-data-" + m.Scope.UnitID
	args := []string{"volume", "create", "--driver", "local", "--label", owner + "unit=" + m.Scope.UnitID, "--label", owner + "project=" + m.Scope.ProjectID, "--label", owner + "asset=" + m.AssetID, n}
	if _, err := e.EngineCommand(ctx, args...); err != nil {
		return "", err
	}
	raw, err := e.EngineCommand(ctx, "volume", "inspect", n)
	if err != nil {
		return "", err
	}
	var rows []struct {
		Name, Driver    string
		Labels, Options map[string]string
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return "", ErrInvalid
	}
	v := rows[0]
	if v.Name != n || v.Driver != "local" || len(v.Options) > 0 || v.Labels[owner+"project"] != m.Scope.ProjectID || v.Labels[owner+"unit"] != m.Scope.UnitID || v.Labels[owner+"asset"] != m.AssetID {
		return "", ErrInvalid
	}
	return n, nil
}
func create(ctx context.Context, e Engine, m Message) error {
	args := []string{"container", "create", "--pull", "never", "--isolation", m.Manifest.Isolation, "--name", name(m, m.Candidate),
		"--label", owner + "project=" + m.Scope.ProjectID, "--label", owner + "unit=" + m.Scope.UnitID, "--label", owner + "asset=" + m.AssetID, "--label", owner + "run=" + m.Candidate,
		"--label", owner + "snapshot=" + m.Snapshot}
	if m.Manifest.Data {
		v, err := volume(ctx, e, m)
		if err != nil {
			return err
		}
		args = append(args, "--mount", `type=volume,source=`+v+`,target=C:\data`)
	}
	if m.Manifest.ContainerPort > 0 {
		args = append(args, "--publish", fmt.Sprintf("%d:%d/tcp", m.Scope.HostPort, m.Manifest.ContainerPort))
	}
	keys := make([]string, 0, len(m.Manifest.Environment))
	for key := range m.Manifest.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--env", key+"="+m.Manifest.Environment[key])
	}
	_, err := e.EngineCommand(ctx, append(args, m.Manifest.Image)...)
	return err
}

// Execute resumes the same release by its deterministic names. Container labels
// and immutable IDs are checked before any stop, start or removal.
func Execute(ctx context.Context, e Engine, h Host, m Message) Receipt {
	r := Receipt{QueryID: m.QueryID, RunID: m.RunID, HostBuild: strconv.Itoa(h.Build), State: "unknown", Reason: "inspect_required"}
	if !m.Valid(time.Now()) {
		return r
	}
	before, err := lookup(ctx, e, m, m.Previous)
	if err != nil || m.Previous != "" && before == nil {
		return r
	}
	next, err := lookup(ctx, e, m, m.Candidate)
	if err != nil {
		return r
	}
	if next != nil && (next.Config.Image != m.Manifest.Image || next.Config.Labels[owner+"snapshot"] != m.CandidateSnapshot) {
		return r
	}
	raw, err := e.EngineCommand(ctx, "container", "ls", "--no-trunc", "--filter", "label="+owner+"unit="+m.Scope.UnitID, "--format", "{{.ID}}")
	if err != nil {
		return r
	}
	for _, id := range strings.Fields(string(raw)) {
		if (before == nil || before.ID != id) && (next == nil || next.ID != id) {
			return r
		}
	}
	ver, reason := imageCheck(ctx, e, m, h)
	r.ImageBuild = ver
	if reason != "" {
		if m.Action == "check" || next == nil && (before == nil || healthy(before)) {
			r.State, r.Reason = "failed", reason
		}
		return r
	}
	if m.Action == "check" {
		r.State, r.Reason = "succeeded", "compatible"
		return r
	}
	if next == nil {
		if m.Action == "rollback" {
			return r
		}
		if err = create(ctx, e, m); err != nil {
			return r
		}
		next, err = lookup(ctx, e, m, m.Candidate)
		if err != nil || next == nil || next.Config.Image != m.Manifest.Image || next.Config.Labels[owner+"snapshot"] != m.Snapshot {
			return r
		}
	}
	if before != nil && before.State.Running {
		if _, err = e.EngineCommand(ctx, "container", "stop", "--time", "15", before.ID); err != nil {
			return r
		}
	}
	if !next.State.Running {
		_, err = e.EngineCommand(ctx, "container", "start", next.ID)
	}
	if err == nil && waitHealthy(ctx, e, m, m.Candidate) {
		r.State, r.Reason = "succeeded", "healthy"
		return r
	}
	if ctx.Err() != nil {
		return r
	}
	// A failed rollback keeps its target container available for local diagnostics.
	if m.Action == "deploy" {
		_, err = e.EngineCommand(ctx, "container", "rm", "--force", next.ID)
	} else {
		_, err = e.EngineCommand(ctx, "container", "stop", "--time", "15", next.ID)
	}
	if err != nil {
		return r
	}
	if before == nil {
		r.State, r.Reason = "failed", "removed"
		return r
	}
	if _, err = e.EngineCommand(ctx, "container", "start", before.ID); err == nil && waitHealthy(ctx, e, m, m.Previous) {
		r.State, r.Reason = "failed", "restored"
	}
	return r
}
