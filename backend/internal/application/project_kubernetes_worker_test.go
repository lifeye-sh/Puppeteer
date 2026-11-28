package application

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectkube"
)

// The host verifier owns two disposable kind clusters. The release application
// receives only scoped service accounts. Cluster setup, RBAC fault injection and
// direct HTTP checks run outside the application, using separate credentials.
func TestProjectKubernetesWorkerRelease(t *testing.T) {
	dir := os.Getenv("NT_TEST_KUBERNETES_WORKERS")
	if dir == "" {
		t.Skip("run scripts/project-release/verify-kubernetes-workers.py")
	}
	if os.Getenv("NT_TEST_DATABASE_URL") == "" {
		t.Fatal("the worker acceptance test requires its own database")
	}
	wait := func(name string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Minute)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
		}
		t.Fatalf("worker verifier timed out at %s", name)
	}
	signal := func(name string, value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err = os.WriteFile(path+".tmp", raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	var images struct{ Old, New string }
	raw, err := os.ReadFile(filepath.Join(dir, "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &images); err != nil || images.Old == images.New || images.New == "" {
		t.Fatal("invalid worker image pair", err)
	}

	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project := postID(t, srv, "/api/projects", map[string]string{"slug": "worker-release", "name": "Worker rollout"}, owner)
	base := "/api/projects/" + project
	component := postID(t, srv, base+"/components", componentInput(), owner)
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(component, env)
	unit["mode"], unit["targetOS"] = "kubernetes", "linux"
	u := postID(t, srv, base+"/units", unit, owner)
	cred := postID(t, srv, "/api/admin/credentials", credInput("worker-asset"), owner)
	var targets []projectkube.Target
	for i, name := range []string{"east", "west"} {
		a := postID(t, srv, "/api/admin/assets", assetInput("worker-"+name, cred, ""), owner)
		postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": a, "version": i + 1}, owner)
		targets = append(targets, projectkube.Target{AssetID: a, Cluster: name, Namespace: "nt-acceptance", Deployment: "web", Container: "app", Image: images.New})
	}
	path := createKubeAcceptancePlan(t, srv, owner, base, component, u, targets)
	signal("targets.json", map[string]any{"projectId": project, "unitId": u, "targets": targets, "planPath": path})
	wait("clusters.json")
	t.Setenv("NT_RELEASE_KUBERNETES_CONFIG", filepath.Join(dir, "clusters.json"))
	action := func(i int, action string, code int) kubeRun {
		t.Helper()
		r := call(t, srv.URL, "POST", path, kubeAction{AssetID: targets[i].AssetID, Action: action}, owner, origin)
		expect(t, r, code)
		var run kubeRun
		if code == 200 {
			if err := json.Unmarshal(r.body, &run); err != nil {
				t.Fatal(err)
			}
			if run.Previous != images.Old || run.ID == "" {
				t.Fatalf("invalid frozen prior image for %s", targets[i].Cluster)
			}
		}
		return run
	}
	observe := func(i int, expected string) kubeRun {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		var run kubeRun
		for time.Now().Before(deadline) {
			run = action(i, "observe", 200)
			if run.State == expected {
				return run
			}
			if run.State != "progressing" && run.State != "rolling_back" {
				t.Fatalf("unexpected state %s", run.State)
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("%s did not reach %s", targets[i].Cluster, expected)
		return run
	}
	list := func() []kubeItem {
		t.Helper()
		r := call(t, srv.URL, "GET", path, nil, owner, origin)
		expect(t, r, 200)
		var listing kubeList
		if err := json.Unmarshal(r.body, &listing); err != nil || len(listing.Items) != 2 {
			t.Fatal("invalid cluster results", err)
		}
		return listing.Items
	}
	action(0, "deploy", 200)
	east := observe(0, "ready")
	action(1, "deploy", 403)
	items := list()
	if items[0].Run == nil || items[0].Run.ID != east.ID || items[0].Run.State != "ready" || items[1].LastFailure != "denied" {
		t.Fatal("partial result was not persisted")
	}
	signal("west-denied.json", items)
	wait("retry-west.ok")
	action(1, "deploy", 200)
	west := observe(1, "ready")
	items = list()
	if items[1].LastFailure != "" || items[0].Run.ID != east.ID || items[1].Run.ID != west.ID {
		t.Fatal("unexpected retry result")
	}
	signal("both-ready.json", items)
	wait("rollback.ok")
	for i := range targets {
		action(i, "rollback", 200)
		observe(i, "restored")
	}
	signal("restored.json", list())
}
