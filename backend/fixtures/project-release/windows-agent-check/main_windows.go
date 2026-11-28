//go:build windows

// Exercises the production nt-agent CLI and Windows SCM with a disposable
// loopback enrollment/controller peer. It refuses every existing installation.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/connectivity/agentwire"
	"puppeteer/backend/internal/platform/winprivate"
)

type peer struct {
	mu                sync.Mutex
	token, key, id    string
	enrolled, rotated bool
	connections       int
	ready             chan int
}

func secret() string {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func (p *peer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	switch r.URL.Path {
	case "/api/agent/v1/enroll":
		var v connectivity.Enrollment
		if r.Method != "POST" || p.enrolled || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&v) != nil || v.RegistrationToken != p.token || v.OS != "windows" {
			p.mu.Unlock()
			w.WriteHeader(403)
			return
		}
		p.enrolled = true
		result := connectivity.Enrolled{AgentID: p.id, DeviceKey: p.key, CredentialVersion: 1, ProtocolVersion: "nt-agent.v1"}
		p.mu.Unlock()
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(result)
		return
	case "/api/agent/v1/rotate":
		var v struct {
			NextKey string `json:"nextKey"`
		}
		if !p.enrolled || p.rotated || r.Header.Get("Authorization") != "Bearer "+p.key || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&v) != nil || len(v.NextKey) != 64 || v.NextKey == p.key {
			p.mu.Unlock()
			w.WriteHeader(403)
			return
		}
		p.key = v.NextKey
		p.rotated = true
		p.mu.Unlock()
		w.WriteHeader(204)
		return
	case "/api/agent/v1/connect":
		if !p.enrolled || r.Header.Get("Authorization") != "Bearer "+p.key {
			p.mu.Unlock()
			w.WriteHeader(403)
			return
		}
		p.connections++
		epoch := p.connections
		rotate := !p.rotated
		p.mu.Unlock()
		ws, e := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{agentwire.Protocol}})
		if e != nil {
			return
		}
		defer ws.CloseNow()
		conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
		mux, e := yamux.Server(conn, agentwire.MuxConfig())
		if e != nil {
			return
		}
		defer mux.Close()
		stream, e := mux.AcceptStream()
		if e != nil {
			return
		}
		defer stream.Close()
		var hello agentwire.Control
		if agentwire.ReadJSON(stream, &hello) != nil || hello.Type != "hello" {
			return
		}
		payload, _ := json.Marshal(map[string]any{"agentId": p.id, "heartbeatSeconds": 10})
		if agentwire.WriteJSON(stream, agentwire.Control{V: 1, Type: "hello_ack", ID: hello.ID, Epoch: int64(epoch), Payload: payload}) != nil {
			return
		}
		if !rotate {
			p.ready <- epoch
		}
		for {
			var msg agentwire.Control
			if agentwire.ReadJSON(stream, &msg) != nil {
				return
			}
			if msg.Type == "heartbeat" {
				body, _ := json.Marshal(map[string]bool{"rotate": rotate})
				if agentwire.WriteJSON(stream, agentwire.Control{V: 1, Type: "heartbeat_ack", ID: msg.ID, Epoch: int64(epoch), Payload: body}) != nil {
					return
				}
			}
		}
	default:
		p.mu.Unlock()
		w.WriteHeader(404)
	}
}
func localCert() (tls.Certificate, []byte, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return tls.Certificate{}, nil, e
	}
	n, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if e != nil {
		return tls.Certificate{}, nil, e
	}
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: n, IsCA: true, BasicConstraintsValid: true, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	raw, e := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, key.Public(), key)
	if e != nil {
		return tls.Certificate{}, nil, e
	}
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), nil
}

type evidence struct {
	Passed            bool
	Results           []string
	Error             string `json:",omitempty"`
	EvidenceDirectory string `json:",omitempty"`
}

func check(out *evidence) (err error) {
	if e := winprivate.RequireLocalSystem(); e != nil {
		return e
	}
	windir, e := windows.GetWindowsDirectory()
	if e != nil {
		return e
	}
	volume := filepath.VolumeName(windir)
	root := volume + `\NT-PDR-Agent`
	if _, e = os.Lstat(root); !errors.Is(e, os.ErrNotExist) {
		return errors.New("existing or inaccessible fixed Agent root; stopped before mutation")
	}
	manager, e := mgr.Connect()
	if e != nil {
		return e
	}
	svc, e := manager.OpenService("NextTerminalAgent")
	manager.Disconnect()
	if e == nil {
		svc.Close()
		return errors.New("existing SCM Agent; stopped before mutation")
	}
	if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return e
	}
	path, e := os.Executable()
	if e != nil {
		return e
	}
	agent := filepath.Join(filepath.Dir(path), "nt-agent-accept.exe")
	if _, e = os.Stat(agent); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	p := &peer{token: secret(), key: secret(), id: uuid.NewString(), ready: make(chan int, 10)}
	cert, ca, e := localCert()
	if e != nil {
		return e
	}
	server := httptest.NewUnstartedServer(p)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	inputs := volume + `\NT-PDR-agent-cli-` + uuid.NewString()
	store := winprivate.MachineStore{}
	if e = store.CreateDirectory(inputs); e != nil {
		return e
	}
	caPath := filepath.Join(inputs, "accept-ca.pem")
	if e = store.Create(caPath, ca); e != nil {
		return e
	}
	run := func(action string, extra ...string) (string, error) {
		args := append([]string{"--windows-service", action, "--service-root", root}, extra...)
		cmd := exec.CommandContext(ctx, agent, args...)
		if action == "enroll" {
			cmd.Stdin = strings.NewReader(p.token + "\n")
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if e := cmd.Run(); e != nil {
			return "", fmt.Errorf("%s: %w (%s)", action, e, strings.TrimSpace(stderr.String()))
		}
		var result struct {
			State string `json:"state"`
		}
		if e := json.Unmarshal(stdout.Bytes(), &result); e != nil {
			return "", e
		}
		return result.State, nil
	}
	must := func(action, state string, extra ...string) error {
		s, e := run(action, extra...)
		if e != nil {
			return e
		}
		if state != s {
			return fmt.Errorf("%s observed %q, expected %q", action, s, state)
		}
		return nil
	}
	enroll := []string{"--endpoint", server.URL, "--name", "work-isolated-acceptance", "--token-file", "-", "--windows-ca-file", caPath}
	if e = must("enroll", "enrolled", enroll...); e != nil {
		return e
	}
	if _, e = run("enroll", enroll...); e == nil {
		return errors.New("one-time registration was repeated")
	}
	out.Results = append(out.Results, "production CLI registered via pinned loopback TLS; duplicate enrollment denied")
	if e = must("install", "stopped", "--config", filepath.Join(root, "agent.json")); e != nil {
		return e
	}
	installed := true
	defer func() {
		if installed {
			if ce := must("stop", "stopped"); ce != nil {
				err = errors.Join(err, ce)
				return
			}
			if _, ce := run("uninstall"); ce != nil {
				err = errors.Join(err, ce)
				return
			}
		}
		if ce := must("status", "absent"); ce != nil {
			err = errors.Join(err, ce)
			return
		}
		binary, ce := os.ReadFile(agent)
		if ce != nil {
			err = errors.Join(err, ce)
			return
		}
		sum := sha256.Sum256(binary)
		if ce = archiveAgentEvidence(p.id, inputs, hex.EncodeToString(sum[:])); ce != nil {
			err = errors.Join(err, ce)
			return
		}
		out.EvidenceDirectory = inputs

	}()
	if e = must("install", "stopped", "--config", filepath.Join(root, "agent.json")); e != nil {
		return e
	}
	out.Results = append(out.Results, "SCM automatic LocalSystem service installed and repeated install kept the same service")
	if e = must("start", "running"); e != nil {
		return e
	}
	if _, e = run("uninstall"); e == nil {
		return errors.New("running service allowed uninstall")
	}
	select {
	case <-p.ready:
	case <-ctx.Done():
		return errors.New("timed out awaiting rotated TLS Agent connection")
	}
	out.Results = append(out.Results, "actual authenticated yamux handshake, heartbeat, device-key rotation and reconnect verified")
	if e = must("stop", "stopped"); e != nil {
		return e
	}
	if e = must("start", "running"); e != nil {
		return e
	}
	select {
	case <-p.ready:
	case <-ctx.Done():
		return errors.New("timed out awaiting SCM restart reconnect")
	}
	if e = must("status", "running"); e != nil {
		return e
	}
	if e = must("stop", "stopped"); e != nil {
		return e
	}
	if e = must("uninstall", "delete_pending"); e != nil {
		return e
	}
	installed = false
	out.Results = append(out.Results, "production status, stop, restart, reconnect, stop and uninstall verified")
	return nil
}
func main() {
	finish := flag.String("finish", "", "archive only the exact previously uninstalled test instance")
	id := flag.String("device", "", "expected fixture device UUID for --finish")
	hash := flag.String("agent-sha256", "", "expected production test CLI SHA256 for --finish")
	flag.Parse()
	out := evidence{}
	var e error
	if *finish != "" {
		e = archiveAgentEvidence(*id, *finish, *hash)
		if e == nil {
			out.Results = []string{"exact uninstalled fixture identity, TLS peer and binary checked; private copies verified; fixed root released"}
			out.EvidenceDirectory = *finish
		}
	} else {
		e = check(&out)
	}
	if e != nil {
		out.Error = e.Error()
	} else {
		out.Passed = true
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	if !out.Passed {
		os.Exit(1)
	}
}
