package agent

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func storedConfig(t *testing.T, path string) Config {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err = json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConfigPersistenceFailure(t *testing.T) {
	dir := configTestDir(t)
	cfg := Config{Endpoint: "https://localhost", DeviceKey: strings.Repeat("a", 64)}
	path := filepath.Join(dir, "missing", "agent.json")
	if err := Rotate(context.Background(), path, &cfg); err == nil {
		t.Fatal("missing parent accepted")
	}
	if cfg.PendingKey != "" {
		t.Fatal("unpersisted key published in memory")
	}
	path = filepath.Join(dir, "agent.json")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	large := cfg
	large.BasicPassword = strings.Repeat("x", 16384)
	if err := SaveConfig(path, large); err == nil {
		t.Fatal("oversize config saved")
	}
	if storedConfig(t, path).BasicPassword != "" {
		t.Fatal("oversize write changed original")
	}
}

func TestRotationTransportAndDurableRetry(t *testing.T) {
	dir := configTestDir(t)
	path := filepath.Join(dir, "agent.json")
	backup := filepath.Join(dir, "pending.json")
	oldKey := strings.Repeat("a", 64)
	var pending string
	calls := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/agent/v1/rotate" || r.Method != "POST" || r.Header.Get("X-Entry") != "private-gateway" || r.Header.Get("X-NT-Agent-Key") != oldKey {
			t.Error("rotation bypassed configured transport or device authentication")
			w.WriteHeader(400)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != "gateway" || p != "password" {
			t.Error("missing gateway authentication")
			w.WriteHeader(400)
			return
		}
		var body struct {
			NextKey string `json:"nextKey"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.NextKey) != 64 {
			t.Error("invalid next key")
			w.WriteHeader(400)
			return
		}
		raw, err := os.ReadFile(path)
		var disk Config
		if err != nil || json.Unmarshal(raw, &disk) != nil || disk.PendingKey != body.NextKey || disk.DeviceKey != oldKey {
			t.Error("request sent before pending key persisted")
			w.WriteHeader(400)
			return
		}
		if calls == 1 {
			pending = body.NextKey
			w.WriteHeader(503)
			return
		}
		if body.NextKey != pending {
			t.Error("retry changed pending key")
		}
		if calls == 2 {
			// Inject a local commit failure after the remote acknowledgement.
			if err := os.Rename(path, backup); err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			if err := os.Mkdir(path, 0700); err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Endpoint: srv.URL, DeviceKey: oldKey, CAFile: ca, BasicUsername: "gateway", BasicPassword: "password", Headers: map[string]string{"X-Entry": "private-gateway"}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(context.Background(), path, &cfg); err == nil {
		t.Fatal("503 accepted")
	}
	if calls != 1 || cfg.PendingKey == "" || cfg.DeviceKey != oldKey || cfg.PendingKey != storedConfig(t, path).PendingKey {
		t.Fatal("pending key not retained")
	}
	cfg = storedConfig(t, path) // Restart resumes the same pending key.
	if err := Rotate(context.Background(), path, &cfg); err == nil {
		t.Fatal("local commit failure ignored")
	}
	if calls != 2 || cfg.PendingKey != pending || cfg.DeviceKey != oldKey {
		t.Fatal("memory advanced before durable commit")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	cfg = storedConfig(t, path)
	if err := Rotate(context.Background(), path, &cfg); err != nil {
		t.Fatal(err)
	}
	disk := storedConfig(t, path)
	if calls != 3 || cfg.PendingKey != "" || cfg.DeviceKey != pending || disk.DeviceKey != pending || disk.PendingKey != "" {
		t.Fatal("rotation did not commit")
	}
}
