//go:build windows

package projectiisjob

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
)

// Run explicitly as LocalSystem on the designated pilot. All native site,
// pool, directory and loopback port names are unique to this test invocation.
func TestIISPilot(t *testing.T) {
	if !strings.EqualFold(os.Getenv("NT_PDR_IIS_PILOT"), os.Getenv("COMPUTERNAME")) || os.Getenv("NT_PDR_IIS_PILOT") == "" {
		t.Skip("requires an explicitly designated IIS test asset")
	}
	if err := winprivate.RequireLocalSystem(); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"iis-static", "iis-aspnet"} {
		t.Run(mode, func(t *testing.T) { pilotSite(t, mode) })
	}
	if os.Getenv("NT_PDR_CORE_ZIP") != "" {
		t.Run("aspnet-core", func(t *testing.T) { pilotSite(t, "aspnet-core") })
	}
	if os.Getenv("NT_PDR_IIS_PROXY") == "1" {
		t.Run("iis-proxy", func(t *testing.T) { pilotSite(t, "iis-proxy") })
	}
}

func pilotID() string {
	var b [16]byte
	rand.Read(b[:])
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func pilotSite(t *testing.T, mode string) {
	ctx := t.Context()
	o := projectfilejob.Owner{ProjectID: pilotID(), UnitID: pilotID(), TargetID: pilotID(), RunnerID: pilotID()}
	base := filepath.Join(os.Getenv("SystemDrive")+string(filepath.Separator), "NT-PDR-IIS-"+o.UnitID)
	private, public := base+"-private", base+"-public"
	if err := (winprivate.MachineStore{}).CreateDirectory(private); err != nil {
		t.Fatal("create private root", err)
	}
	if err := winprivate.CreatePublicationRoot(public); err != nil {
		t.Fatal("create public root", err)
	}
	root, err := os.OpenRoot(private)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err = listener.Close(); err != nil {
		t.Fatal(err)
	}
	s := projectiis.Scope{Mode: mode, Site: projectiis.Spec{Identity: projectiis.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID, SiteName: "pilot", PoolName: "pilot"}, PhysicalPath: public, ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []projectiis.Binding{{Protocol: "http", IPAddress: "127.0.0.1", Port: port, Hostname: "release.test"}}}}
	path := "health.txt"
	healthPath := "/" + path
	if mode == "iis-proxy" {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pdr/health":
				fmt.Fprint(w, "upstream-ok")
			case "/pdr/query":
				fmt.Fprint(w, r.URL.Query().Get("value"))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)
		s.Site.UpstreamPort = upstream.Listener.Addr().(*net.TCPAddr).Port
		healthPath = "/pdr/health"
	}
	if mode == "iis-aspnet" {
		s.Site.ManagedRuntimeVersion = "v4.0"
		path = "health.aspx"
		healthPath = "/" + path
	}
	if mode == "aspnet-core" {
		s.Mode = "iis-aspnet"
		path = "version.txt"
		healthPath = "/health"
	}
	tlsPort := 0
	thumb := os.Getenv("NT_PDR_IIS_CERT")
	if mode == "iis-static" && thumb != "" {
		tlsListener, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		tlsPort = tlsListener.Addr().(*net.TCPAddr).Port
		if e = tlsListener.Close(); e != nil {
			t.Fatal(e)
		}
		s.Site.Bindings = append(s.Site.Bindings, projectiis.Binding{Protocol: "https", IPAddress: "127.0.0.1", Port: tlsPort, Hostname: "release.test", SNI: true, CertificateThumbprint: thumb})
		tree, e := winprivate.OpenMachineTree(root)
		if e != nil {
			t.Fatal(e)
		}
		bootstrap, e := tree.CreateDirectory("bootstrap")
		if e != nil {
			t.Fatal(e)
		}
		bootstrap.Close()
		tree.Close()
		existing := siteFor(root, s, nil)
		if _, e = projectiis.Install(ctx, existing); e != nil {
			t.Fatal("create dedicated TLS site", e)
		}
		duplicate := existing
		duplicate.Identity.UnitID = pilotID()
		if _, e = projectiis.Install(ctx, duplicate); e == nil {
			t.Fatal("claim conflicting TLS bindings")
		}
		s.AdoptExisting = true
		t.Logf("dedicated initial HTTPS registration and conflicting site refusal verified port=%d", tlsPort)
	}
	rendered, err := projectiis.Render(s.Site)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("site=%s pool=%s port=%d state=%s", rendered.SiteName, rendered.PoolName, port, private)
	if err = Check(ctx, root, o, s, true); err != nil {
		t.Fatal("provision", err)
	}
	defer func() {
		err := withState(context.Background(), root, o, s, false, func(j *state, _ recorder) error {
			if j.Candidate != nil {
				return ErrConflict
			}
			_, err := projectiis.Stop(context.Background(), siteFor(root, s, j.Current))
			return err
		})
		if err != nil {
			t.Errorf("stop dedicated pilot: %v", err)
		}
	}()
	digest, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	proxySite := siteFor(root, s, nil)
	var activeProxyArtifact string
	for rev, version := range []string{"initial-failure", "one", "two", "bad-upgrade", "one"} {
		var archive bytes.Buffer
		w := zip.NewWriter(&archive)
		if mode == "aspnet-core" {
			files, err := zip.OpenReader(os.Getenv("NT_PDR_CORE_ZIP"))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files.File {
				if f.FileInfo().IsDir() {
					continue
				}
				if f.Name == path {
					t.Fatal("sample contains mutable version marker")
				}
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				dst, err := w.Create(f.Name)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.Copy(dst, rc)
				rc.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			files.Close()
		}
		file, err := w.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		body := version
		if mode == "iis-aspnet" {
			body = `<%@ Page Language="C#" %><% Response.ContentType = "text/plain"; Response.Write("` + version + `"); %>`
		}
		if _, err = file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		want, expected := version, projectrunner.Succeeded
		if mode == "iis-proxy" {
			data, err := projectiis.ProxyPackage(s.Site.UpstreamPort)
			if err != nil {
				t.Fatal(err)
			}
			archive.Reset()
			archive.Write(data)
			want = "upstream-ok"
		}
		if rev == 0 || rev == 3 {
			want, expected = "unmatched", projectrunner.Failed
		}
		h := projectprocess.Health{Kind: "http", Port: port, Path: healthPath, ExpectedStatus: 200, BodySHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(want))), Timeout: 2 * time.Second, Interval: time.Second, Attempts: 12}
		start := time.Now().UTC()
		q := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: pilotID(), ProjectID: o.ProjectID, PlanID: pilotID(), PlanSHA256: strings.Repeat("a", 64), RunID: pilotID(), TargetID: o.TargetID, StepID: pilotID(), ActorID: pilotID(), RunnerID: o.RunnerID, LeaseEpoch: int64(rev + 1)}, UnitID: o.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.LocalPlatform(), ArtifactSHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())), ArtifactSize: int64(archive.Len()), ExpectedRevision: int64(rev), IssuedAt: start, Deadline: start.Add(6 * time.Minute), IIS: &projectrunner.IISBinding{ScopeSHA256: digest, Health: h}}
		q.RetainVersions = 2
		hash, err := q.Digest()
		if err != nil {
			t.Fatal(err)
		}
		g := projectrunner.FileGrant{Binding: q.Binding, UnitID: o.UnitID, RequestSHA256: hash, Platform: q.Platform, ExpiresAt: q.Deadline}
		r, err := Execute(ctx, root, o, s, q, g, archive.Bytes())
		if err != nil || r.State != expected {
			t.Fatalf("%s deployment: state=%s err=%v", version, r.State, err)
		}
		if tlsPort != 0 && expected == projectrunner.Succeeded {
			raw, e := os.ReadFile(os.Getenv("NT_PDR_IIS_CERT_DER"))
			if e != nil {
				t.Fatal(e)
			}
			cert, e := x509.ParseCertificate(raw)
			if e != nil {
				t.Fatal(e)
			}
			roots := x509.NewCertPool()
			roots.AddCert(cert)
			transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "release.test", MinVersion: tls.VersionTLS12}}
			client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
			req, e := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://127.0.0.1:%d/health.txt", tlsPort), nil)
			if e != nil {
				t.Fatal(e)
			}
			req.Host = "release.test"
			response, e := client.Do(req)
			if e != nil {
				t.Fatal("real HTTPS binding", e)
			}
			content, e := io.ReadAll(io.LimitReader(response.Body, 256))
			response.Body.Close()
			transport.CloseIdleConnections()
			if e != nil || response.StatusCode != 200 || string(content) != version {
				t.Fatal("unexpected HTTPS content", response.StatusCode)
			}
		}
		if mode == "iis-proxy" {
			wantState := "Started"
			switch version {
			case "initial-failure":
				wantState = "Stopped"
				if r.Reason != "health_failed_removed" || r.CurrentArtifactSHA256 != "" {
					t.Fatalf("first failure left a current release: %+v", r)
				}
			case "bad-upgrade":
				if r.Reason != "health_failed_rolled_back" || activeProxyArtifact == "" || r.CurrentArtifactSHA256 != activeProxyArtifact {
					t.Fatalf("failed upgrade did not restore the prior artifact: %+v", r)
				}
			default:
				// The fixed proxy package has identical bytes across releases.
				// Each successful request must activate its own publication.
				proxySite.PhysicalPath = filepath.Join(public, "unit-"+o.UnitID, "release-"+q.Binding.RequestID, "payload")
				activeProxyArtifact = q.ArtifactSHA256
			}
			observed, err := projectiis.Inspect(ctx, proxySite)
			if err != nil || observed.SiteState != wantState || observed.PoolState != wantState || observed.PhysicalPath != proxySite.PhysicalPath {
				t.Fatalf("proxy %s expected %s at %q, IIS returned %+v: %v", version, wantState, proxySite.PhysicalPath, observed, err)
			}
			t.Logf("proxy %s site=%s pool=%s physicalPath=%s", version, observed.SiteState, observed.PoolState, observed.PhysicalPath)
		}
		if mode == "iis-proxy" && version != "initial-failure" {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/pdr/query?value=query-preserved", port), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = "release.test"
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
			resp.Body.Close()
			if err != nil || resp.StatusCode != 200 || string(body) != "query-preserved" {
				t.Fatal("proxy query or response mismatch", resp.StatusCode)
			}
			t.Logf("proxy %s forwarded request path and query, HTTP %d", version, resp.StatusCode)
		}
		if expected == projectrunner.Succeeded && r.Retention != "complete" {
			t.Fatalf("retirement deferred for revision %d", rev)
		}
		if expected == projectrunner.Succeeded {
			entries, err := os.ReadDir(root.Name())
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "stage-") {
					count++
				}
			}
			if count > 2 {
				t.Fatalf("retention left %d candidates", count)
			}
		}
		if _, err = Confirm(ctx, root, o, s, q, false); err != nil {
			t.Fatal("confirm", err)
		}
		if _, err = Execute(ctx, root, o, s, q, g, archive.Bytes()); err == nil {
			t.Fatal("duplicate execution accepted")
		}
		t.Logf("revision=%d label=%s state=%s reason=%s", r.Revision, version, r.State, r.Reason)
	}
}
