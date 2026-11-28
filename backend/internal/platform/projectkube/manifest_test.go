package projectkube

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestFrozenClusterTargets(t *testing.T) {
	east := Target{AssetID: uuid.NewString(), Cluster: "east", Namespace: "app", Deployment: "web", Container: "api", Image: "registry.example/team/app@sha256:" + strings.Repeat("b", 64)}
	west := east
	west.AssetID, west.Cluster = uuid.NewString(), "west"
	check := func(items []Target, assets []string, entry string, want bool) {
		t.Helper()
		var out bytes.Buffer
		z := zip.NewWriter(&out)
		file, e := z.Create(entry)
		if e != nil {
			t.Fatal(e)
		}
		if e = json.NewEncoder(file).Encode(map[string]any{"version": 1, "targets": items}); e != nil {
			t.Fatal(e)
		}
		if e = z.Close(); e != nil {
			t.Fatal(e)
		}
		_, e = ReadManifest(out.Bytes(), assets)
		if (e == nil) != want {
			t.Fatalf("accepted=%v entry=%s targets=%+v", e == nil, entry, items)
		}
	}
	ids := []string{east.AssetID, west.AssetID}
	check([]Target{east, west}, ids, "kubernetes-release.json", true)
	check([]Target{east, east}, ids, "kubernetes-release.json", false)
	check([]Target{east}, ids, "kubernetes-release.json", false)
	check([]Target{east, west}, ids, "../kubernetes-release.json", false)
	for _, mutate := range []func(*Target){
		func(t *Target) { t.Image = "registry.example/team/app:latest" }, func(t *Target) { t.Namespace = "../default" },
		func(t *Target) { t.Deployment = "wrong/name" }, func(t *Target) { t.AssetID = uuid.NewString() },
		func(t *Target) { t.Cluster = "east" }, func(t *Target) { t.Image = "registry.example/team/app@sha256:abcd" },
	} {
		bad := west
		mutate(&bad)
		check([]Target{east, bad}, ids, "kubernetes-release.json", false)
	}
}
