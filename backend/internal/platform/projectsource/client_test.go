package projectsource

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

func sample(t *testing.T) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("source artifact")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(sum[:])
}
func TestSourceEndpointAndSelectionBoundaries(t *testing.T) {
	for _, url := range []string{"http://example.com", "https://user:password@example.com", "https://example.com/?secret=x", "https://example.com/#fragment", "https://example.com/a/../b", "https://example.com/%2e%2e", "https://example.com\\foo"} {
		if _, err := endpoint(url, false); err == nil {
			t.Fatal("unsafe endpoint accepted")
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "169.254.169.254", "::", "224.0.0.1", "10.0.0.1", "fc00::1", "fe80::1"} {
		if allowedAddress(net.ParseIP(ip), false, false) {
			t.Fatal("private address accepted", ip)
		}
	}
	if allowedAddress(net.ParseIP("8.8.8.8"), true, true) || allowedAddress(net.ParseIP("169.254.169.254"), true, false) || !allowedAddress(net.ParseIP("10.0.0.1"), true, true) {
		t.Fatal("private endpoint policy")
	}
	_, sha := sample(t)
	s := Selection{Job: "folder/job", RunID: 3, ArtifactPath: "dist/app.zip", SHA256: sha}
	if s.Validate("jenkins") != nil {
		t.Fatal("valid Jenkins selection rejected")
	}
	for _, v := range []string{"../job", "a/../b", "a//b", "a?token=x", "a%2fb", "a\\b"} {
		bad := s
		bad.Job = v
		if bad.Validate("jenkins") == nil {
			t.Fatal("unsafe job accepted")
		}
	}
	s.RunID = 0
	if s.Validate("jenkins") == nil {
		t.Fatal("mutable build selector")
	}
}
func TestGitHubArtifactEvidenceAndRace(t *testing.T) {
	data, sha := sample(t)
	head := strings.Repeat("a", 40)
	sel := Selection{Repository: "team/app", RunID: 42, ArtifactID: 12, CommitSHA: head, SHA256: sha}
	for _, mode := range []string{"success", "fork", "expired", "wrong-run", "failed", "wrong-digest", "changed-after-download", "private-redirect"} {
		t.Run(mode, func(t *testing.T) {
			downloaded := false
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("source authentication")
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case "/repos/team/app/actions/runs/42":
					conclusion := "success"
					repoID := 10
					if mode == "failed" || mode == "changed-after-download" && downloaded {
						conclusion = "failure"
					}
					if mode == "fork" {
						repoID = 11
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "status": "completed", "conclusion": conclusion, "head_sha": head, "repository": map[string]any{"id": 10, "full_name": "team/app"}, "head_repository": map[string]any{"id": repoID}})
				case "/repos/team/app/actions/artifacts/12":
					run := 42
					hash := sha
					if mode == "wrong-run" {
						run = 41
					}
					if mode == "wrong-digest" {
						hash = strings.Repeat("b", 64)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 12, "expired": mode == "expired", "size_in_bytes": len(data), "digest": "sha256:" + hash, "workflow_run": map[string]any{"id": run, "repository_id": 10, "head_repository_id": 10, "head_sha": head}})
				case "/repos/team/app/actions/artifacts/12/zip":
					downloaded = true
					if mode == "private-redirect" {
						w.Header().Set("Location", "https://127.0.0.1:1/private?token=secret")
						w.WriteHeader(302)
						return
					}
					_, _ = w.Write(data)
				default:
					w.WriteHeader(404)
				}
			})
			server := httptest.NewServer(handler)
			defer server.Close()
			client, err := newClient(server.URL, "github", "", "fixture-token", true)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			result, err := client.Fetch(context.Background(), sel)
			if mode == "success" {
				if err != nil || !bytes.Equal(result.Data, data) || result.Selection != sel {
					t.Fatal("valid source artifact failed", err)
				}
			} else if err == nil {
				t.Fatal("invalid source evidence accepted", mode)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatal("remote credential exposed")
			}
		})
	}
}
func TestJenkinsArtifactEvidence(t *testing.T) {
	data, sha := sample(t)
	sel := Selection{Job: "team/app", RunID: 3, ArtifactPath: "dist/app.zip", SHA256: sha}
	for _, mode := range []string{"success", "building", "failed", "missing", "duplicate", "wrong-number", "corrupt", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				u, p, ok := r.BasicAuth()
				if !ok || u != "reader" || p != "fixture-token" {
					t.Error("Jenkins authentication")
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case "/ci/job/team/job/app/3/api/json":
					number := 3
					result := "SUCCESS"
					artifacts := []map[string]string{{"relativePath": "dist/app.zip"}}
					if mode == "wrong-number" {
						number = 4
					}
					if mode == "failed" {
						result = "FAILURE"
					}
					if mode == "missing" {
						artifacts = nil
					}
					if mode == "duplicate" {
						artifacts = append(artifacts, artifacts[0])
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"number": number, "building": mode == "building", "result": result, "artifacts": artifacts})
				case "/ci/job/team/job/app/3/artifact/dist/app.zip":
					if mode == "redirect" {
						w.Header().Set("Location", "http://127.0.0.1:1/")
						w.WriteHeader(302)
						return
					}
					if mode == "corrupt" {
						_, _ = w.Write([]byte("corrupt"))
						return
					}
					_, _ = w.Write(data)
				default:
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client, err := NewJenkins(server.URL+"/ci", "reader", "fixture-token", true)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			result, err := client.Fetch(context.Background(), sel)
			if mode == "success" {
				if err != nil || !bytes.Equal(result.Data, data) {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("invalid build accepted", mode)
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("private endpoint dialed without opt-in") }))
	defer server.Close()
	if _, err := NewJenkins(server.URL, "reader", "token", false); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

// A fixed completed build is read from the isolated real Jenkins container.
// This does not submit a new build or modify Jenkins configuration.
func TestJenkinsLabFixedArtifact(t *testing.T) {
	token := os.Getenv("NT_PDR_JENKINS_TOKEN")
	if token == "" {
		t.Skip("isolated Jenkins credential not configured")
	}
	number, err := strconv.ParseInt(os.Getenv("NT_PDR_JENKINS_BUILD"), 10, 64)
	if err != nil {
		t.Fatal("invalid lab build number")
	}
	client, err := NewJenkins("http://jenkins-real:8080", "pdr-lab", token, true)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	out, err := client.Fetch(context.Background(), Selection{Job: "pdr-sample", RunID: number, ArtifactPath: "app.zip", SHA256: os.Getenv("NT_PDR_JENKINS_SHA256")})
	if err != nil || len(out.Data) == 0 {
		t.Fatal("fixed real Jenkins artifact failed", err)
	}
	clear(out.Data)
}
