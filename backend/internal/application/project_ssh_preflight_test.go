//go:build linux

package application

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectssh"
)

// Run only inside the opt-in ssh fixture image, with an ephemeral unlocked
// tester account and the current helper at its production absolute path.
func localPreflightOpenSSH(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie) (string, int, string, string) {
	t.Helper()
	credential := postID(t, srv, "/api/admin/credentials", map[string]any{"name": "preflight-client", "kind": "private-key", "username": "tester", "generate": true}, owner)
	cred, err := a.vault.Get(context.Background(), credential)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/run", "pdr-ssh-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "authorized_keys"), []byte(cred.PublicKey), 0644); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	hostkey := filepath.Join(dir, "hostkey")
	if err = os.WriteFile(hostkey, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	conf := fmt.Sprintf("ListenAddress 127.0.0.1\nPort %d\nHostKey %s\nPidFile %s/pid\nAllowUsers tester\nPermitRootLogin no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nAllowTcpForwarding no\nX11Forwarding no\nPermitTTY no\nStrictModes yes\nAuthorizedKeysFile %s/authorized_keys\n", port, hostkey, dir, dir)
	config := filepath.Join(dir, "sshd_config")
	if err = os.WriteFile(config, []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	proc := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", config)
	var log bytes.Buffer
	proc.Stderr = &log
	if err = proc.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.Wait() }()
	t.Cleanup(func() {
		_ = proc.Process.Kill()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		if t.Failed() {
			t.Log(log.String())
		}
	})
	expected := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); {
		v, err := connectivity.Discover(context.Background(), "127.0.0.1", port)
		if err == nil && v.PublicKey == expected {
			return "127.0.0.1", port, credential, expected
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("OpenSSH fixture did not advertise its pinned key")
	return "", 0, "", ""
}

func TestProjectSSHPreflight(t *testing.T) {
	ctx := context.Background()
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "ssh-preflight")
	base := "/api/projects/" + f.Project
	directory := t.TempDir()
	var host, credential, publicKey string
	var port int
	if os.Getenv("NT_PDR_OPENSSH") == "1" {
		host, port, credential, publicKey = localPreflightOpenSSH(t, a, srv, owner)
		directory = "/home/tester"
	} else {
		var signer ssh.Signer
		host, port, signer = sshTargetOptions(t, "", nil, func(command string, ch ssh.Channel) uint32 {
			if command != projectssh.Command {
				t.Error("unexpected remote command")
				return 1
			}
			if err := projectssh.Serve(ctx, ch, ch); err != nil {
				return 1
			}
			return 0
		})
		publicKey = string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
		if err := pool.QueryRow(ctx, "SELECT credential_id FROM assets WHERE id=$1", f.Asset).Scan(&credential); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE assets SET host=$2,port=$3,credential_id=$4 WHERE id=$1", f.Asset, host, port, credential); err != nil {
		t.Fatal(err)
	}
	cfg := processDefinition("linux")
	cfg.Deployment = &projectrelease.DeploymentConfig{Directory: directory, RetainVersions: 3, Systemd: &projectrelease.SystemdConfig{Name: "app-preflight", User: "tester", Restart: "no"}}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/runtime", projectrelease.RuntimeInput{Version: f.Input.UnitVersion, Config: cfg}, owner, origin), 204)
	f.Input.UnitVersion++
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	path := base + "/plans/" + plan["id"].(string) + "/preflight/ssh"
	input := projectSSHInput{AssetID: f.Asset, Snapshot: plan["snapshotSha256"].(string)}
	post := func(v projectSSHInput) result { return call(t, srv.URL, "POST", path, v, owner, origin) }
	expect(t, post(input), 409)
	expect(t, post(projectSSHInput{AssetID: uuid.NewString(), Snapshot: input.Snapshot}), 403)
	expect(t, post(projectSSHInput{AssetID: f.Asset, Snapshot: strings.Repeat("0", 64)}), 409)
	var actor string
	if err := pool.QueryRow(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", f.Project).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	trust := connectivity.Trust{AssetID: f.Asset, Host: host, Port: port, PublicKey: publicKey}
	if err := a.connectivity.Save(ctx, trust, actor); err != nil {
		t.Fatal(err)
	}
	r = post(input)
	expect(t, r, 200)
	v := object(t, r)
	e := v["evidence"].(map[string]any)
	if e["directory"] != "present" || e["writable"] != true || e["freeBytes"].(float64) == 0 || v["architectureMatches"] != true || v["diskSufficient"] != true || strings.Contains(string(r.body), "PLAN_SECRET") {
		t.Fatal(string(r.body))
	}
	var accesses int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM secret_access_events WHERE purpose='project_ssh_preflight'").Scan(&accesses); err != nil || accesses != 1 {
		t.Fatal(accesses, err)
	}
	// Rotating a server key without trusting the replacement must prevent observation.
	_, badKey, _ := ed25519.GenerateKey(rand.Reader)
	bad, _ := ssh.NewSignerFromKey(badKey)
	trust.Version = 1
	trust.PublicKey = string(ssh.MarshalAuthorizedKey(bad.PublicKey()))
	if err := a.connectivity.Save(ctx, trust, actor); err != nil {
		t.Fatal(err)
	}
	expect(t, post(input), 502)
	t.Logf("transport=SSH fixed_helper=yes directory=%s arch=%s writable=%v free_bytes=%.0f archive_plus_expanded=%.0f hostkey_mismatch_rejected=yes", e["directory"], e["architecture"], e["writable"], e["freeBytes"], v["requiredBytes"])
}
