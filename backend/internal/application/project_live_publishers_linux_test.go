//go:build linux

package application

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
)

type publisherConnection struct {
	URL        string `json:"url"`
	HookID     string `json:"hookId"`
	UnitID     string `json:"unitId"`
	DeliveryID string `json:"deliveryId"`
}
type publisherEvidence struct {
	publisherConnection
	PlanID            string `json:"planId"`
	CreatedResponses  int    `json:"createdResponses"`
	ReplayedResponses int    `json:"replayedResponses"`
	Drafts            int    `json:"drafts"`
	Receipts          int    `json:"receipts"`
	Audits            int    `json:"audits"`
	Approvals         int    `json:"approvals"`
	Runs              int    `json:"runs"`
}
type publisherReport struct {
	ProjectID        string                        `json:"projectId"`
	SourcePlanID     string                        `json:"sourcePlanId"`
	SourceRunID      string                        `json:"sourceRunId"`
	ReleaseVersionID string                        `json:"releaseVersionId"`
	ArtifactSHA256   string                        `json:"artifactSha256"`
	ArtifactSource   string                        `json:"artifactSource"`
	Publishers       map[string]*publisherEvidence `json:"publishers"`
}

func liveArtifact(t *testing.T) (data []byte, kind, digest string) {
	t.Helper()
	filename, expected := os.Getenv("NT_PDR12_ARTIFACT_FILE"), os.Getenv("NT_PDR12_ARTIFACT_SHA256")
	if filename == "" && expected == "" {
		return nil, "generated-test-zip", ""
	}
	if filename == "" || len(expected) != 64 {
		t.Fatal("a supplied release ZIP requires its SHA-256")
	}
	f, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, int64(projectrelease.MaxArtifact)+1))
	if err != nil || len(data) == 0 || len(data) > projectrelease.MaxArtifact {
		t.Fatal("release ZIP unavailable or outside project artifact size bounds")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if hash != expected {
		t.Fatal("release ZIP SHA-256 differs from the selected upstream artifact")
	}
	return data, "supplied-zip", hash
}

// Publish complete files only. Never overwrite paths from another run.
func liveFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture destination must be unused: %s", filepath.Base(path))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".pdr12-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(mode)
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		t.Fatal(err)
	}
}
func liveJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	liveFile(t, path, append(b, '\n'), 0644)
}

func livePublisherTLS(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	now := time.Now().UTC()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "PDR-12 isolated publisher CA"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "pdr12-control"}, NotBefore: root.NotBefore, NotAfter: root.NotAfter, DNSNames: []string{"pdr12-control", "localhost", "host.docker.internal"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der, rootDER}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
}

func (f *planScheduleFixture) publisherEvidence(t *testing.T, out *publisherEvidence, sourceRun, version, digest string) {
	t.Helper()
	ctx := context.Background()
	var verified bool
	err := f.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM release_plans p WHERE p.id=$1 AND p.unit_id=$2 AND p.promotion_source_plan_id=$3
		AND p.status='draft' AND p.release_version_id=$4 AND p.snapshot->'artifact'->>'sha256'=$5 AND p.promotion_run_ids=ARRAY[$6::uuid])`,
		out.PlanID, out.UnitID, f.file.Plan, version, digest, sourceRun).Scan(&verified)
	if err != nil || !verified {
		t.Fatal("production draft does not pin the verified source receipt", err)
	}
	err = f.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM release_plans WHERE project_id=$1 AND promotion_source_plan_id=$2 AND unit_id=$3),
		(SELECT count(*) FROM release_plan_hook_deliveries WHERE project_id=$1 AND plan_id=$4 AND hook_id=$5 AND delivery_id=$6),
		(SELECT count(*) FROM operation_logs WHERE action='project.plan_webhooks.delivered' AND details->>'planId'=$4::uuid::text AND details->>'hookId'=$5::uuid::text AND details->>'deliveryId'=$6::uuid::text AND actor_id=$7),
		(SELECT count(*) FROM release_plan_reviews WHERE project_id=$1 AND plan_id=$4),
		(SELECT count(*) FROM release_file_runs WHERE project_id=$1 AND unit_id=$3)
		+(SELECT count(*) FROM release_service_runs WHERE project_id=$1 AND unit_id=$3)
		+(SELECT count(*) FROM release_windows_runs WHERE project_id=$1 AND unit_id=$3)
		+(SELECT count(*) FROM release_probe_runs r JOIN release_plans p ON p.id=r.plan_id WHERE r.project_id=$1 AND p.unit_id=$3)`,
		f.file.Project, f.file.Plan, out.UnitID, out.PlanID, out.HookID, out.DeliveryID, f.file.Actor).Scan(&out.Drafts, &out.Receipts, &out.Audits, &out.Approvals, &out.Runs)
	if err != nil {
		t.Fatal(err)
	}
	reviews := readTargets(t, f.srv, f.owner, f.base+"/plans/"+out.PlanID+"/reviews")
	if out.Drafts != 1 || out.Receipts != 1 || out.Audits != 1 || out.Approvals != 0 || out.Runs != 0 || reviews["requireApproval"] != true || len(reviews["items"].([]any)) != 0 {
		t.Fatalf("unexpected production draft evidence: %+v", *out)
	}
}

// Starts a disposable, enrolled TLS Agent and exposes only the two machine
// routes to CI. The management API and Agent session stay on loopback.
func TestPDR12LivePublishers(t *testing.T) {
	if os.Getenv("NT_PDR12_LIVE") != "1" {
		t.Skip("external publisher acceptance disabled")
	}
	root := os.Getenv("NT_PDR12_FIXTURE_DIR")
	if !filepath.IsAbs(root) || os.Getenv("NT_TEST_DATABASE_URL") == "" {
		t.Fatal("an absolute fixture output directory and isolated test database are required")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ready.json", "result.json"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("public fixture output directory must be unused")
		}
	}
	data, origin, expected := liveArtifact(t)
	f := newPlanScheduleFixtureWithArtifact(t, data)
	second := f.addProductionTarget(t, "jenkins-prod")
	run := f.success(t)
	report := publisherReport{ProjectID: f.file.Project, SourcePlanID: f.file.Plan, SourceRunID: run, ArtifactSource: origin, Publishers: map[string]*publisherEvidence{}}
	err := f.pool.QueryRow(t.Context(), `SELECT p.release_version_id,r.request->>'artifactSha256' FROM release_file_runs r JOIN release_plans p ON p.id=r.plan_id
		WHERE r.id=$1 AND r.plan_id=$2 AND r.state='succeeded' AND r.receipt->>'state'='succeeded' AND r.receipt->'binding'->>'planSha256'=p.snapshot_sha256`, run, f.file.Plan).Scan(&report.ReleaseVersionID, &report.ArtifactSHA256)
	if err != nil || len(report.ArtifactSHA256) != 64 || (expected != "" && expected != report.ArtifactSHA256) {
		t.Fatal("source Agent did not deploy the selected release digest", err)
	}
	cert, ca := livePublisherTLS(t)
	paths := map[string]string{}
	for _, name := range []string{"github", "jenkins"} {
		dest := f.dest
		if name == "jenkins" {
			dest = second
		}
		dir := filepath.Join(root, name)
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			t.Fatal(err)
		}
		secret := hex.EncodeToString(key)
		clear(key)
		secretID := postID(t, f.srv, f.base+"/secrets", projectrelease.SecretInput{Name: "PUBLISHER_" + strings.ToUpper(name), Value: secret}, f.owner)
		hook := postID(t, f.srv, f.base+"/plan-webhooks", projectrelease.PlanWebhookInput{Name: name, UnitID: dest, SourcePlanID: f.file.Plan, SecretID: secretID, SecretVersion: 1}, f.owner)
		event := os.Getenv("NT_PDR12_" + strings.ToUpper(name) + "_DELIVERY_ID")
		if event == "" {
			event = uuid.NewString()
		}
		if !canonicalHookID(event) {
			t.Fatal("expected a canonical publisher delivery UUID")
		}
		path := "/api/project-hooks/" + hook + "/deliver"
		paths[path] = name
		connection := publisherConnection{URL: "https://pdr12-control:18443" + path, HookID: hook, UnitID: dest, DeliveryID: event}
		report.Publishers[name] = &publisherEvidence{publisherConnection: connection}
		secretPath := filepath.Join(dir, "secret")
		liveFile(t, secretPath, []byte(secret), 0600)
		t.Cleanup(func() {
			if e := os.Remove(secretPath); e != nil && !errors.Is(e, os.ErrNotExist) {
				t.Error(e)
			}
		})
		liveFile(t, filepath.Join(dir, "ca.pem"), ca, 0644)
		liveJSON(t, filepath.Join(dir, "hook.json"), connection)
	}
	type observation struct {
		name    string
		receipt projectrelease.PromotionDraftReceipt
	}
	observed := make(chan observation, 32)
	handler := f.app.Handler()
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 32 << 10,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name, ok := paths[r.URL.Path]
			if !ok || r.Method != http.MethodPost || r.Header.Get("X-NT-Delivery") != report.Publishers[name].DeliveryID {
				http.NotFound(w, r)
				return
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, r)
			for k, values := range res.Header() {
				for _, v := range values {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(res.Code)
			if _, err := w.Write(res.Body.Bytes()); err != nil {
				return
			}
			if res.Code != http.StatusOK {
				return
			}
			var receipt projectrelease.PromotionDraftReceipt
			if json.Unmarshal(res.Body.Bytes(), &receipt) != nil || !projectrelease.ValidID(receipt.PlanID) {
				return
			}
			select {
			case observed <- observation{name, receipt}:
			case <-r.Context().Done():
			}
		}),
	}
	listener, err := net.Listen("tcp", ":18443")
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- server.ServeTLS(listener, "", "") }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := server.Shutdown(ctx); e != nil {
			t.Error(e)
		}
	})
	liveJSON(t, filepath.Join(root, "ready.json"), report)
	t.Log("verified source receipt ready; waiting for two independent publisher deliveries and retries")
	timer := time.NewTimer(30 * time.Minute)
	defer timer.Stop()
	for completed := 0; completed < len(report.Publishers); {
		select {
		case <-t.Context().Done():
			t.Fatal("publisher acceptance interrupted")
		case <-timer.C:
			t.Fatal("publisher acceptance timed out")
		case err := <-exited:
			t.Fatal("publisher TLS endpoint stopped", err)
		case obs := <-observed:
			out := report.Publishers[obs.name]
			prior := out.CreatedResponses == 1 && out.ReplayedResponses > 0
			if out.PlanID != "" && out.PlanID != obs.receipt.PlanID {
				t.Fatal("publisher retries returned different plan IDs")
			}
			out.PlanID = obs.receipt.PlanID
			if obs.receipt.Replayed {
				out.ReplayedResponses++
			} else {
				out.CreatedResponses++
			}
			if out.CreatedResponses > 1 {
				t.Fatal("publisher created multiple drafts")
			}
			if !prior && out.CreatedResponses == 1 && out.ReplayedResponses > 0 {
				completed++
			}
		}
	}
	for _, p := range report.Publishers {
		f.publisherEvidence(t, p, run, report.ReleaseVersionID, report.ArtifactSHA256)
	}
	if report.Publishers["github"].PlanID == report.Publishers["jenkins"].PlanID {
		t.Fatal("publisher destinations shared a draft")
	}
	liveJSON(t, filepath.Join(root, "result.json"), report)
}
