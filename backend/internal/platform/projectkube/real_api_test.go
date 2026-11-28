package projectkube

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Supply an extracted controller-tools envtest bundle. This test always starts
// a fresh loopback API server and etcd. It does not read the user's kubeconfig.
func TestConnectorWithLocalKubernetesAPI(t *testing.T) {
	bin := os.Getenv("NT_TEST_KUBE_BIN")
	if bin == "" {
		t.Skip("set NT_TEST_KUBE_BIN to envtest binaries")
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	port := func() int {
		t.Helper()
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	start := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, name), args...)
		log, e := os.CreateTemp(dir, name+"-*.log")
		if e != nil {
			t.Fatal(e)
		}
		cmd.Stdout, cmd.Stderr = log, log
		if e = cmd.Start(); e != nil {
			log.Close()
			t.Fatal(e)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = log.Close()
			if t.Failed() {
				b, _ := os.ReadFile(log.Name())
				if len(b) > 2400 {
					b = b[len(b)-2400:]
				}
				t.Logf("%s: %s", name, b)
			}
		})
	}
	etcd := "http://127.0.0.1:" + fmt.Sprint(port())
	peer := "http://127.0.0.1:" + fmt.Sprint(port())
	start("etcd", "--data-dir="+filepath.Join(dir, "etcd"), "--listen-client-urls="+etcd, "--advertise-client-urls="+etcd, "--listen-peer-urls="+peer, "--initial-advertise-peer-urls="+peer, "--initial-cluster=default="+peer)
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kube-test"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	serverCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	ca := write("ca.crt", serverCert)
	keyfile := write("tls.key", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	admin, operator := uuid.NewString(), uuid.NewString()
	tokens := write("tokens.csv", []byte(admin+",dev-admin,admin-id,system:masters\n"+operator+",release-operator,operator-id,system:authenticated\n"))
	apiPort := port()
	server := "https://127.0.0.1:" + fmt.Sprint(apiPort)
	start("kube-apiserver", "--etcd-servers="+etcd, "--secure-port="+fmt.Sprint(apiPort), "--bind-address=127.0.0.1", "--advertise-address=127.0.0.1", "--tls-cert-file="+ca, "--tls-private-key-file="+keyfile, "--service-cluster-ip-range=10.30.0.0/24", "--authorization-mode=RBAC", "--anonymous-auth=false", "--service-account-issuer=https://nt-test.invalid", "--service-account-key-file="+keyfile, "--service-account-signing-key-file="+keyfile, "--token-auth-file="+tokens, "--cert-dir="+dir)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(serverCert)
	client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}, Timeout: 3 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	call := func(method, path, token string, body any) (int, []byte) {
		var stream io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			stream = bytes.NewReader(raw)
		}
		req, e := http.NewRequest(method, server+path, stream)
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, e := client.Do(req)
		if e != nil {
			return 0, nil
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return res.StatusCode, raw
	}
	deadline := time.Now().Add(50 * time.Second)
	for {
		if code, _ := call("GET", "/readyz", admin, nil); code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("API server did not become ready")
		}
		time.Sleep(200 * time.Millisecond)
	}
	post := func(path string, body any) map[string]any {
		t.Helper()
		code, b := call("POST", path, admin, body)
		if code != 201 {
			t.Fatalf("create %s returned %d: %s", path, code, b)
		}
		var out map[string]any
		if e := json.Unmarshal(b, &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	ns := "orders"
	project, unit, asset := uuid.NewString(), uuid.NewString(), uuid.NewString()
	repo := "registry.example.org/team/web"
	old := repo + "@sha256:" + strings.Repeat("a", 64)
	next := repo + "@sha256:" + strings.Repeat("b", 64)
	meta := map[string]string{"name": "web", "namespace": ns}
	post("/api/v1/namespaces", map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]string{"name": ns}})
	rbac := "/apis/rbac.authorization.k8s.io/v1/namespaces/" + ns
	post(rbac+"/roles", map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": meta, "rules": []any{map[string]any{"apiGroups": []string{"apps"}, "resources": []string{"deployments"}, "resourceNames": []string{"web"}, "verbs": []string{"get", "patch"}}}})
	post(rbac+"/rolebindings", map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": meta, "roleRef": map[string]string{"kind": "Role", "apiGroup": "rbac.authorization.k8s.io", "name": "web"}, "subjects": []any{map[string]string{"kind": "User", "name": "release-operator", "apiGroup": "rbac.authorization.k8s.io"}}})
	path := "/apis/apps/v1/namespaces/orders/deployments"
	app := map[string]string{"app": "web"}
	d := post(path, map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "web", "namespace": "orders", "labels": map[string]string{"release.next-terminal.io/project": project, "release.next-terminal.io/unit": unit}}, "spec": map[string]any{"replicas": 1, "selector": map[string]any{"matchLabels": app}, "template": map[string]any{"metadata": map[string]any{"labels": app}, "spec": map[string]any{"containers": []any{map[string]string{"name": "app", "image": old}}}}}})
	uid := d["metadata"].(map[string]any)["uid"].(string)
	target := Target{AssetID: asset, Cluster: "east", Namespace: ns, Deployment: "web", Container: "app", Image: next}
	config := struct {
		Clusters []cluster `json:"clusters"`
	}{[]cluster{{Name: "east", Server: server, CAFile: ca, TokenFile: write("operator", []byte(operator)), Grants: []grant{{ProjectID: project, UnitID: unit, AssetID: asset, Namespace: ns, Deployment: "web", Container: "app", UID: uid, Repository: repo}}}}}
	data, _ := json.Marshal(config)
	c, e := Load(write("config.json", data), project, unit, target)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	prior, e := c.Observe(ctx)
	if e != nil || prior.Image != old || prior.Ready {
		t.Fatalf("initial state: %+v %v", prior, e)
	}
	marker := uuid.NewString()
	current, e := c.Change(ctx, prior, next, marker)
	if e != nil || current.Image != next || current.Marker != marker {
		t.Fatalf("apply: %+v %v", current, e)
	}
	if _, e = c.Change(ctx, prior, next, uuid.NewString()); !errors.Is(e, ErrOwnership) {
		t.Fatal("stale API mutation accepted", e)
	}
	restored, e := c.Change(ctx, current, old, uuid.NewString())
	if e != nil || restored.Image != old {
		t.Fatalf("restore: %+v %v", restored, e)
	}
	if code, _ := call("GET", "/apis/apps/v1/namespaces/default/deployments/web", operator, nil); code != 403 {
		t.Fatal("namespace boundary", code)
	}
	if code, _ := call("GET", path+"/other", operator, nil); code != 403 {
		t.Fatal("resource boundary", code)
	}
}
