//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/platform/winprivate"
)

func enrollmentTree(t *testing.T) *winprivate.MachineTree {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := winprivate.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	tree, err := winprivate.OpenUserTree(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tree.Close() })
	return tree
}

func TestWindowsAgentEnrollmentDurableIntent(t *testing.T) {
	for _, mode := range []string{"success", "rejected", "truncated", "invalid-identity", "bad-protocol", "oversized", "write-failure"} {
		t.Run(mode, func(t *testing.T) {
			tree := enrollmentTree(t)
			calls := 0
			token := strings.Repeat("a", 64)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" || r.URL.Path != "/api/agent/v1/enroll" {
					t.Error("wrong enrollment endpoint")
				}
				intent, err := tree.ReadFile("enrollment.json", 16384)
				if err != nil || strings.Contains(string(intent), token) {
					t.Error("missing intent or persisted secret", err)
				}
				var input connectivity.Enrollment
				if json.NewDecoder(r.Body).Decode(&input) != nil || input.RegistrationToken != token || input.OS != "windows" || input.Name != "win-test" {
					t.Error("invalid identity request")
				}
				if mode == "rejected" {
					w.WriteHeader(403)
					return
				}
				w.WriteHeader(201)
				if mode == "truncated" {
					_, _ = w.Write([]byte(`{"agentId":`))
					return
				}
				if mode == "oversized" {
					_, _ = w.Write([]byte(strings.Repeat("x", 16385)))
					return
				}
				response := connectivity.Enrolled{AgentID: serviceFixture().AgentID, DeviceKey: strings.Repeat("b", 64), CredentialVersion: 1, ProtocolVersion: "nt-agent.v1"}
				if mode == "invalid-identity" {
					response.AgentID = "bad"
				}
				if mode == "bad-protocol" {
					response.ProtocolVersion = "other"
				}
				if mode == "write-failure" {
					dir, err := tree.CreateDirectory("agent.json")
					if err != nil {
						t.Error(err)
					} else {
						dir.Close()
					}
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()
			config := agent.Config{Endpoint: server.URL}
			err := enrollWindowsIntoTree(context.Background(), tree, installationFixture().Root, config, "win-test", token, server.Client())
			if mode == "success" {
				if err != nil {
					t.Fatal(err)
				}
				raw, err := tree.ReadFile("agent.json", winprivate.MaxBytes)
				if err != nil {
					t.Fatal(err)
				}
				var saved agent.Config
				if json.Unmarshal(raw, &saved) != nil || saved.AgentID != serviceFixture().AgentID || saved.DeviceKey != strings.Repeat("b", 64) {
					t.Fatal("credentials not saved")
				}
			} else if !errors.Is(err, errWindowsEnrollmentUncertain) {
				t.Fatal("lost uncertain outcome", err)
			}
			if err := enrollWindowsIntoTree(context.Background(), tree, installationFixture().Root, config, "win-test", token, server.Client()); err == nil || calls != 1 {
				t.Fatal("repeated non-idempotent request", calls, err)
			}
		})
	}
}

func TestWindowsAgentEnrollmentRejectsBeforeMutation(t *testing.T) {
	for _, mode := range []string{"http", "bad-token", "empty-name", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			tree := enrollmentTree(t)
			c := agent.Config{Endpoint: "https://127.0.0.1:1"}
			token, name := strings.Repeat("a", 64), "win-test"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "http":
				c.Endpoint = "http://127.0.0.1:1"
			case "bad-token":
				token = "secret"
			case "empty-name":
				name = " "
			case "canceled":
				cancel()
			}
			if err := enrollWindowsIntoTree(ctx, tree, installationFixture().Root, c, name, token, http.DefaultClient); err == nil {
				t.Fatal("accepted invalid enrollment")
			}
			if _, err := tree.ReadFile("enrollment.json", 16384); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("wrote intent before validation", err)
			}
		})
	}
}
