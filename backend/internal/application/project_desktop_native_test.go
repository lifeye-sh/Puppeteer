package application

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The external Windows tool enrolls its real interactive user and consumes
// the real API over TLS. Only public material travels through the exchange.
func TestDesktopNativeTLS(t *testing.T) {
	exchange := os.Getenv("NT_DESKTOP_TEST_EXCHANGE")
	if exchange == "" {
		t.Skip("requires native Windows tool and private exchange directory")
	}
	external := os.Getenv("NT_DESKTOP_TEST_ORIGIN")
	u, e := url.Parse(external)
	if e != nil || u.Scheme != "https" || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("expected HTTPS loopback origin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	write := func(name string, data []byte) {
		t.Helper()
		dst := filepath.Join(exchange, name)
		if e := os.WriteFile(dst+".tmp", data, 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Rename(dst+".tmp", dst); e != nil {
			t.Fatal(e)
		}
	}
	wait := func(name string) []byte {
		t.Helper()
		for {
			data, e := os.ReadFile(filepath.Join(exchange, name))
			if e == nil {
				return data
			}
			if !errors.Is(e, os.ErrNotExist) {
				t.Fatal(e)
			}
			select {
			case <-ctx.Done():
				t.Fatal("Windows client timeout: " + name)
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, app, srv := r02Server(t, false)
	app.config.AllowedOrigins = append(app.config.AllowedOrigins, external)
	operator := loginAs(t, srv, "accept-admin")
	project, _, asset, env, _, original, _ := windowsPlanFixture(t, srv, operator, false)
	_, _, plan := createWindowsFilesPlan(t, srv, operator, project, asset, env, original)
	planID := plan["id"].(string)
	path := "/api/projects/" + project + "/plans/" + planID + "/desktop-session"
	now := time.Now()
	rootKey, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Ephemeral desktop test root"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(15 * time.Minute), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, e := x509.CreateCertificate(rand.Reader, ca, ca, &rootKey.PublicKey, rootKey)
	if e != nil {
		t.Fatal(e)
	}
	write("root.cer", caDER)
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	ca, e = x509.ParseCertificate(caDER)
	if e != nil {
		t.Fatal(e)
	}
	crlURL := os.Getenv("NT_DESKTOP_TEST_CRL")
	crl, e := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: now.Add(-time.Minute), NextUpdate: ca.NotAfter}, ca, rootKey)
	if e != nil {
		t.Fatal(e)
	}
	crlListener, e := net.Listen("tcp", ":29820")
	if e != nil {
		t.Fatal(e)
	}
	crlServer := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pkix-crl")
		w.Write(crl)
	})}
	defer crlServer.Close()
	go crlServer.Serve(crlListener)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "desktop test listener"}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, IPAddresses: []net.IP{net.ParseIP(u.Hostname())}, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, CRLDistributionPoints: []string{crlURL}}
	cert, e := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, rootKey)
	if e != nil {
		t.Fatal(e)
	}
	// The test runner publishes this port exclusively on host loopback.
	listener, e := net.Listen("tcp", ":29819")
	if e != nil {
		t.Fatal(e)
	}
	edge := http.Server{Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second}
	defer edge.Close()
	go edge.Serve(tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{cert, caDER}, PrivateKey: key}}}))
	config, _ := json.Marshal(map[string]string{"projectId": project, "planId": planID, "assetId": asset, "snapshotSha256": plan["snapshotSha256"].(string)})
	write("binding.json", config)
	var enrollment desktopEnrollment
	if e = json.Unmarshal(wait("enrollment.json"), &enrollment); e != nil {
		t.Fatal(e)
	}
	for _, step := range []struct{ action, expected, file string }{{"launch", "exited", "launch"}, {"enable_login", "waiting_login", "login"}} {
		enrollment.AssetID = asset
		enrollment.Operation = step.action
		issued := call(t, srv.URL, "POST", path+"/challenges", enrollment, operator, origin)
		expect(t, issued, 200)
		write(step.file+"-challenge.json", issued.body)
		var receipt desktopEvidence
		if e = json.Unmarshal(wait(step.file+"-report.json"), &receipt); e != nil {
			t.Fatal(e)
		}
		imported := call(t, srv.URL, "POST", path+"/observations", receipt, operator, origin)
		expect(t, imported, 200)
		got := object(t, imported)
		if got["state"] != step.expected || got["operation"] != step.action {
			t.Fatal("native action result", got["state"], got["operation"])
		}
		expect(t, call(t, srv.URL, "POST", path+"/observations", receipt, operator, origin), 409)
		t.Log("native signed receipt", step.action, got["state"])
	}
}
