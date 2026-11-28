package projectcompose

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func randomID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	s := hex.EncodeToString(b[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}
func TestClientRequiresTrustedConfiguration(t *testing.T) {
	c := Client{Binary: "docker"}
	if _, err := c.command(context.Background(), nil, "info"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestNativeContainerEvidence(t *testing.T) {
	file := os.Getenv("NT_PDR_COMPOSE_INPUT")
	if file == "" {
		t.Skip("requires native Docker evidence")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		Identity Identity
		Config   Config
	}
	if err = json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	d, err := Render(input.Identity, "amd64", input.Config)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(filepath.Dir(file), "first-health-inspect.log"))
	if err != nil {
		t.Fatal(err)
	}
	var out Status
	if err = json.Unmarshal(raw, &out.Containers); err != nil {
		t.Fatal(err)
	}
	if len(out.Containers) != 1 {
		t.Fatal("missing native container")
	}
	if _, err = verifyContainers(d, input.Config, out); err != nil {
		t.Fatal("native evidence rejected", err)
	}
	for _, change := range []func(*Container){
		func(c *Container) { c.Config.User = "0:0" },
		func(c *Container) { c.HostConfig.Privileged = true },
		func(c *Container) { c.HostConfig.ReadonlyRootfs = false },
		func(c *Container) { c.HostConfig.CapAdd = []string{"SYS_ADMIN"} },
		func(c *Container) { c.HostConfig.Binds = []string{"/:/host"} },
		func(c *Container) { c.HostConfig.PidsLimit = 0 },
		func(c *Container) { c.Config.Labels["io.next-terminal.unit"] = "other" },
		func(c *Container) { c.Config.Labels["io.next-terminal.definition"] = strings.Repeat("0", 64) },
		func(c *Container) { c.Config.Cmd = []string{"node", "changed.js"} },
	} {
		var changed Status
		if err = json.Unmarshal(raw, &changed.Containers); err != nil {
			t.Fatal(err)
		}
		change(&changed.Containers[0])
		if _, err = verifyContainers(d, input.Config, changed); !errors.Is(err, ErrConflict) {
			t.Fatal("changed native resource accepted", err)
		}
	}
}
func TestComposeRealLifecycle(t *testing.T) {
	if os.Getenv("NT_PDR_COMPOSE_TEST") != "1" {
		t.Skip("requires explicit isolated Compose acceptance")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	binary := os.Getenv("NT_PDR_DOCKER_BINARY")
	endpoint := os.Getenv("NT_PDR_DOCKER_ENDPOINT")
	image := os.Getenv("NT_PDR_NODE_IMAGE")
	if !ValidImage(image) {
		t.Fatal("digest-pinned cached Node image required")
	}
	work := t.TempDir()
	config := filepath.Join(work, "docker-config")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	c := Client{Binary: binary, Endpoint: endpoint, ConfigDirectory: config, WorkDirectory: work}
	id := Identity{randomID(t), randomID(t)}
	makeConfig := func(version string) Config {
		script := "require('http').createServer((q,r)=>{r.end('" + version + "|'+process.getuid()+'|'+process.argv.slice(1).join('|'))}).listen(8080,'0.0.0.0')"
		return Config{Services: []Service{{Name: "web", Image: image, Command: []string{"node", "-e", script, "$HOME", "two words"}, UID: 1000, GID: 1000, MemoryMiB: 128, CPUPercent: 100, PIDs: 64, Restart: "no", Ports: []Port{}}}}
	}
	v1, v2 := makeConfig("v1"), makeConfig("v2")
	current := v1
	t.Cleanup(func() {
		clean, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := c.Remove(clean, id, "amd64", current); err != nil {
			t.Errorf("owned Compose cleanup: %v", err)
		}
	})
	check := func(version string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			status, e := c.Inspect(ctx, id, "amd64", current)
			if e == nil && len(status.Containers) == 1 {
				body, readErr := c.command(ctx, nil, "exec", status.Containers[0].ID, "node", "-e", "fetch('http://127.0.0.1:8080').then(r=>r.text()).then(console.log)")
				if readErr == nil && strings.TrimSpace(string(body)) == version+"|1000|$HOME|two words" {
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("unexpected application response", version)
	}
	first, err := c.Apply(ctx, id, "amd64", v1, nil)
	if err != nil {
		t.Fatal("first apply", err)
	}
	check("v1")
	if _, err = c.Apply(ctx, id, "amd64", v1, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("existing resources adopted", err)
	}
	second, err := c.Apply(ctx, id, "amd64", v2, &v1)
	if err != nil {
		t.Fatal("upgrade", err)
	}
	current = v2
	if first.Containers[0].ID == second.Containers[0].ID {
		t.Fatal("upgrade did not replace container")
	}
	check("v2")
	if _, err = c.Stop(ctx, id, "amd64", v1); !errors.Is(err, ErrConflict) {
		t.Fatal("stale config stopped current service", err)
	}
	if _, err = c.Apply(ctx, id, "amd64", v1, &v2); err != nil {
		t.Fatal("rollback", err)
	}
	current = v1
	check("v1")
	if _, err = c.Stop(ctx, id, "amd64", v1); err != nil {
		t.Fatal("stop", err)
	}
	if _, err = c.Apply(ctx, id, "amd64", v1, &v1); err != nil {
		t.Fatal("restart", err)
	}
	check("v1")
	// A container without a healthcheck can exit just after Compose reports it
	// running. Deployment health must observe the process/application separately.
	bad := makeConfig("bad")
	bad.Services[0].Command = []string{"node", "-e", "process.exit(9)"}
	if _, err = c.Apply(ctx, id, "amd64", bad, &v1); err != nil && !errors.Is(err, ErrUncertain) {
		t.Fatal("failed launch", err)
	}
	current = bad
	failed, err := c.Inspect(ctx, id, "amd64", bad)
	if err != nil || len(failed.Containers) != 1 {
		t.Fatal(failed, err)
	}
	exit, err := c.command(ctx, nil, "wait", failed.Containers[0].ID)
	if err != nil || strings.TrimSpace(string(exit)) != "9" {
		t.Fatal("actual process failure not observed", string(exit), err)
	}
	if _, err = c.Apply(ctx, id, "amd64", v1, &bad); err != nil {
		t.Fatal("recover failed launch", err)
	}
	current = v1
	check("v1")
	// Keep all cleanup within the randomly allocated project.
	d, _ := Render(id, "amd64", v1)
	if !strings.HasPrefix(d.ProjectName, "nt-pdr-") {
		t.Fatal(d.ProjectName)
	}
	t.Log("verified first deployment, upgrade, stale receipt refusal, rollback, stop/restart and failure recovery")
}
