package projectcompose

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func fixture() Config {
	return Config{Services: []Service{{Name: "web", Image: "docker.io/library/node@sha256:" + strings.Repeat("a", 64), UID: 1000, GID: 1000, MemoryMiB: 128, CPUPercent: 100, PIDs: 64, Restart: "on-failure", Command: []string{"node", "server.js", "$HOME", "$USER", "two words"}, Ports: []Port{{HostIP: "127.0.0.1", Published: 18080, Target: 8080, Protocol: "tcp"}}}}}
}
func TestDefinitionRejectsInvalidConfig(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Services = nil }, func(c *Config) { c.Services = append(c.Services, c.Services[0]) },
		func(c *Config) { c.Services[0].UID = 0 }, func(c *Config) { c.Services[0].GID = 0 },
		func(c *Config) { c.Services[0].MemoryMiB = 0 }, func(c *Config) { c.Services[0].CPUPercent = 0 },
		func(c *Config) { c.Services[0].PIDs = -1 }, func(c *Config) { c.Services[0].Restart = "bad" },
		func(c *Config) { c.Services[0].Command = []string{"x\n--privileged"} },
		func(c *Config) { c.Services[0].Ports[0].HostIP = "::" }, func(c *Config) { c.Services[0].Ports[0].Protocol = "sctp" },
		func(c *Config) { c.Services[0].Ports[0].Target = 0 },
		func(c *Config) {
			s := c.Services[0]
			s.Name = "other"
			s.Ports = []Port{{HostIP: "0.0.0.0", Published: 18080, Target: 8080, Protocol: "tcp"}}
			c.Services = append(c.Services, s)
		},
	} {
		c := fixture()
		mutate(&c)
		if Validate(c) == nil {
			t.Fatal("invalid config accepted", c)
		}
	}
	for _, s := range []string{"nginx:latest", "docker.io/library/node:20", "https://docker.io/library/node@sha256:" + strings.Repeat("a", 64), "user:pass@docker.io/library/node@sha256:" + strings.Repeat("a", 64), "localhost:0/app@sha256:" + strings.Repeat("a", 64), "docker.io/a/../b@sha256:" + strings.Repeat("a", 64), "docker.io/a@sha256:" + strings.Repeat("A", 64)} {
		if ValidImage(s) {
			t.Fatal(s)
		}
	}
}
func TestDefinitionRender(t *testing.T) {
	id := Identity{"12345678-1234-1234-1234-123456789abc", "22345678-1234-1234-1234-123456789abc"}
	c := fixture()
	d, err := Render(id, "amd64", c)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Render(id, "amd64", c)
	if err != nil || again.SHA256 != d.SHA256 || string(again.Content) != string(d.Content) {
		t.Fatal("non-deterministic render", err)
	}
	var doc map[string]any
	if err = json.Unmarshal(d.Content, &doc); err != nil {
		t.Fatal(err)
	}
	s := doc["services"].(map[string]any)["web"].(map[string]any)
	if s["read_only"] != true || s["user"] != "1000:1000" || s["command"].([]any)[2] != "$$HOME" {
		t.Fatal(s)
	}
	for _, key := range []string{"privileged", "build", "env_file", "volumes", "network_mode", "container_name", "devices"} {
		if _, ok := s[key]; ok {
			t.Fatal("unsafe option rendered", key)
		}
	}
	c.Services[0].Image = "docker.io/library/node@sha256:" + strings.Repeat("b", 64)
	changed, err := Render(id, "amd64", c)
	if err != nil || changed.SHA256 == d.SHA256 {
		t.Fatal("image not bound", err)
	}
	if output := os.Getenv("NT_PDR_COMPOSE_DEFINITION"); output != "" {
		if image := os.Getenv("NT_PDR_NODE_IMAGE"); image != "" {
			cfg := fixture()
			cfg.Services[0].Image = image
			cfg.Services[0].Ports = []Port{}
			cfg.Services[0].Command = []string{"node", "-e", "require('http').createServer((q,r)=>r.end('v1|'+process.getuid()+'|'+process.argv.slice(1).join('|'))).listen(8080,'0.0.0.0')", "$HOME", "two words"}
			if unit := os.Getenv("NT_PDR_COMPOSE_UNIT"); unit != "" {
				id.UnitID = unit
			}
			d, err = Render(id, "amd64", cfg)
			if err != nil {
				t.Fatal(err)
			}
			input, _ := json.Marshal(struct {
				Identity Identity
				Config   Config
			}{id, cfg})
			if err = os.WriteFile(output+".input.json", input, 0600); err != nil {
				t.Fatal(err)
			}
			for _, version := range []string{"v2", "bad"} {
				next := cfg
				next.Services = append([]Service{}, cfg.Services...)
				next.Services[0].Command = append([]string{}, cfg.Services[0].Command...)
				next.Services[0].Command[2] = strings.ReplaceAll(next.Services[0].Command[2], "'v1|'", "'v2|'")
				if version == "bad" {
					next.Services[0].Command = []string{"node", "-e", "process.exit(9)"}
				}
				rendered, err := Render(id, "amd64", next)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(output+"."+version+".json", rendered.Content, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err = os.WriteFile(output, d.Content, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
