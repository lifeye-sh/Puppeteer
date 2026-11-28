package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectkube"
)

type kubeFixture struct {
	sync.Mutex
	target                             projectkube.Target
	project, unit, uid                 string
	marker, image, token               string
	ready, failed, badLabel, loseReply bool
	revision, patches                  int
}

func (f *kubeFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+f.token || r.URL.Path != "/apis/apps/v1/namespaces/"+f.target.Namespace+"/deployments/"+f.target.Deployment {
		w.WriteHeader(403)
		return
	}
	if r.Method == "PATCH" {
		var ops []struct {
			Op, Path string
			Value    any
		}
		if json.NewDecoder(r.Body).Decode(&ops) != nil || len(ops) != 6 || r.Header.Get("Content-Type") != "application/json-patch+json" {
			w.WriteHeader(422)
			return
		}
		tests := map[string]string{"/metadata/uid": f.uid, "/metadata/resourceVersion": strconv.Itoa(f.revision), "/spec/template/spec/containers/1/name": f.target.Container, "/spec/template/spec/containers/1/image": f.image}
		for _, op := range ops[:4] {
			if op.Op != "test" || op.Value != tests[op.Path] {
				w.WriteHeader(409)
				return
			}
			delete(tests, op.Path)
		}
		if len(tests) != 0 || ops[4].Op != "replace" || ops[4].Path != "/spec/template/spec/containers/1/image" || ops[5].Op != "add" || ops[5].Path != "/metadata/annotations/release.next-terminal.io~1run" {
			w.WriteHeader(422)
			return
		}
		f.image = ops[4].Value.(string)
		f.marker = ops[5].Value.(string)
		f.ready = false
		f.revision++
		f.patches++
		if f.loseReply {
			f.loseReply = false
			w.WriteHeader(503)
			return
		}
	} else if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	owner := f.project
	if f.badLabel {
		owner = "another-project"
	}
	meta := map[string]any{"name": f.target.Deployment, "namespace": f.target.Namespace, "uid": f.uid, "generation": f.revision, "resourceVersion": strconv.Itoa(f.revision), "annotations": map[string]string{"release.next-terminal.io/run": f.marker}, "labels": map[string]string{"release.next-terminal.io/project": owner, "release.next-terminal.io/unit": f.unit}}
	spec := map[string]any{"replicas": 2, "template": map[string]any{"spec": map[string]any{"containers": []any{map[string]string{"name": "sidecar", "image": "unrelated"}, map[string]string{"name": f.target.Container, "image": f.image}}}}}
	status := map[string]any{"observedGeneration": f.revision - 1, "replicas": 2, "updatedReplicas": 2, "availableReplicas": 2}
	if f.ready {
		status["observedGeneration"] = f.revision
	}
	if f.failed {
		status["observedGeneration"] = f.revision
		status["availableReplicas"] = 1
		status["conditions"] = []any{map[string]string{"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded"}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta, "spec": spec, "status": status})
}

func TestProjectKubernetesMultiClusterRelease(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project := postID(t, srv, "/api/projects", map[string]string{"slug": "kube-project", "name": "Kubernetes"}, owner)
	base := "/api/projects/" + project
	component := postID(t, srv, base+"/components", componentInput(), owner)
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(component, env)
	unit["mode"] = "kubernetes"
	unit["targetOS"] = "linux"
	u := postID(t, srv, base+"/units", unit, owner)
	cred := postID(t, srv, "/api/admin/credentials", credInput("cluster-asset"), owner)
	const repository = "registry.example.test/team/app"
	previous := repository + "@sha256:" + strings.Repeat("a", 64)
	next := repository + "@sha256:" + strings.Repeat("b", 64)
	dir := t.TempDir()
	var clusters []any
	var targets []projectkube.Target
	var fixtures []*kubeFixture
	for i, name := range []string{"east", "west"} {
		a := postID(t, srv, "/api/admin/assets", assetInput("cluster-"+name, cred, ""), owner)
		postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": a, "version": i + 1}, owner)
		target := projectkube.Target{AssetID: a, Cluster: name, Namespace: "orders", Deployment: "web", Container: "app", Image: next}
		f := &kubeFixture{project: project, unit: u, target: target, uid: uuid.NewString(), image: previous, ready: true, revision: 1, token: uuid.NewString()}
		server := httptest.NewTLSServer(f)
		t.Cleanup(server.Close)
		ca := filepath.Join(dir, name+".pem")
		token := filepath.Join(dir, name+".token")
		for path, data := range map[string][]byte{ca: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), token: []byte(f.token)} {
			if e := os.WriteFile(path, data, 0600); e != nil {
				t.Fatal(e)
			}
		}
		g := map[string]string{"projectId": project, "unitId": u, "assetId": a, "namespace": "orders", "deployment": "web", "container": "app", "uid": f.uid, "repository": repository}
		clusters = append(clusters, map[string]any{"name": name, "server": server.URL, "caFile": ca, "tokenFile": token, "grants": []any{g}})
		targets = append(targets, target)
		fixtures = append(fixtures, f)
	}
	config := filepath.Join(dir, "clusters.json")
	store := func(value any) {
		b, e := json.Marshal(map[string]any{"clusters": value})
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(config, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	store(clusters)
	t.Setenv("NT_RELEASE_KUBERNETES_CONFIG", config)
	path := createKubeAcceptancePlan(t, srv, owner, base, component, u, targets)
	post := func(i int, action string, code int) string {
		t.Helper()
		r := call(t, srv.URL, "POST", path, kubeAction{AssetID: targets[i].AssetID, Action: action}, owner, origin)
		expect(t, r, code)
		if code != 200 {
			return ""
		}
		return object(t, r)["state"].(string)
	}
	assertState := func(i int, action, want string) {
		t.Helper()
		if got := post(i, action, 200); got != want {
			t.Fatalf("%s got %s want %s", action, got, want)
		}
	}
	list := call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, list, 200)
	if len(object(t, list)["items"].([]any)) != 2 || bytes.Contains(list.body, []byte(fixtures[0].token)) {
		t.Fatal("listing")
	}
	fixtures[0].Lock()
	fixtures[0].loseReply = true
	fixtures[0].Unlock()
	post(0, "deploy", 502)
	assertState(0, "deploy", "progressing")
	fixtures[0].Lock()
	if fixtures[0].patches != 1 {
		t.Fatal("duplicate patch")
	}
	fixtures[0].ready = true
	fixtures[0].Unlock()
	assertState(0, "observe", "ready")
	assertState(0, "deploy", "ready")
	// Revoke the west cluster only. East remains independently observable.
	store(clusters[:1])
	post(1, "deploy", 403)
	checkFailure := func(want string) {
		t.Helper()
		response := call(t, srv.URL, "GET", path, nil, owner, origin)
		expect(t, response, 200)
		var listing kubeList
		if err := json.Unmarshal(response.body, &listing); err != nil {
			t.Fatal(err)
		}
		if len(listing.Items) != 2 || listing.Items[0].Run == nil || listing.Items[0].Run.State != "ready" || listing.Items[0].LastFailure != "" || listing.Items[1].LastFailure != want {
			t.Fatalf("unexpected independent cluster results: %+v", listing.Items)
		}
	}
	checkFailure("denied")
	assertState(0, "observe", "ready")
	store(clusters)
	fixtures[1].Lock()
	fixtures[1].badLabel = true
	fixtures[1].Unlock()
	post(1, "deploy", 409)
	fixtures[1].Lock()
	fixtures[1].badLabel = false
	fixtures[1].Unlock()
	assertState(1, "deploy", "progressing")
	checkFailure("")
	fixtures[0].Lock()
	if fixtures[0].patches != 1 {
		t.Fatal("retrying west redeployed east")
	}
	fixtures[0].Unlock()
	assertState(0, "rollback", "rolling_back")
	fixtures[0].Lock()
	fixtures[0].ready = true
	if fixtures[0].image != previous || fixtures[0].patches != 2 {
		t.Fatal("rollback")
	}
	fixtures[0].Unlock()
	assertState(0, "observe", "restored")
	assertState(0, "rollback", "restored")
	fixtures[1].Lock()
	fixtures[1].failed = true
	fixtures[1].Unlock()
	assertState(1, "observe", "failed")
	fixtures[1].Lock()
	fixtures[1].marker = uuid.NewString()
	fixtures[1].Unlock()
	post(1, "rollback", 409)
	assertState(1, "observe", "superseded")
	var uid string
	if e := pool.QueryRow(context.Background(), "SELECT owner_id FROM release_projects WHERE id=$1", project).Scan(&uid); e != nil {
		t.Fatal(e)
	}
	postID(t, srv, "/api/admin/policies/strategy", authorization.PolicyDocument{Name: "kube revoked", Enabled: true, UserIDs: []string{uid}, Actions: map[string]bool{"connect": false}, Timezone: "UTC", Mode: "blacklist"}, owner)
	expect(t, call(t, srv.URL, "GET", path, nil, owner, origin), 403)
	post(0, "observe", 403)
}

func createKubeAcceptancePlan(t *testing.T, srv *httptest.Server, owner *http.Cookie, base, component, u string, targets []projectkube.Target) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	file, e := z.Create("kubernetes-release.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.NewEncoder(file).Encode(map[string]any{"version": 1, "targets": targets}); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(buf.Bytes())
	sha := hex.EncodeToString(sum[:])
	ar := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: "v1", TargetOS: "linux", TargetArch: "amd64", SHA256: sha}, buf.Bytes())
	expect(t, ar, 200)
	artifact := object(t, ar)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: sha, Version: 3}, owner, origin), 204)
	v := object(t, call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: sha}}}, owner, origin))
	resp := call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "multi-cluster", UnitID: u, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, resp, 200)
	return base + "/plans/" + object(t, resp)["id"].(string) + "/kubernetes"
}
