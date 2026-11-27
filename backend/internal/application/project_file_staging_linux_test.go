//go:build linux

package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectfiles"
	"testing"
)

// This exercises the real upload/store/download -> file-stager boundary. It
// deliberately does not route unauthenticated lab actions through the Agent.
func TestProjectArtifactDownloadToFileCandidate(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, unit := targetFixture(t, srv, owner, "file-candidates")
	base := "/api/projects/" + p
	config := configProject(t, srv.URL, owner, p)
	component := config["components"].([]any)[0].(map[string]any)["id"].(string)
	directory := t.TempDir()
	if e := os.Chmod(directory, 0700); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(directory)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	scope := projectfiles.ReleaseOwner{ProjectID: p, UnitID: unit}
	if _, e = projectfiles.InitRelease(context.Background(), root, scope); e != nil {
		t.Fatal(e)
	}
	var receipts []projectfiles.Receipt
	for i, version := range []string{"v1", "v2"} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, e := zw.Create("www/index.html")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write([]byte("<h1>" + version + "</h1>")); e != nil {
			t.Fatal(e)
		}
		if e = zw.Close(); e != nil {
			t.Fatal(e)
		}
		data := buf.Bytes()
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])
		r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: version, TargetOS: "linux", TargetArch: "amd64", SHA256: digest}, data)
		expect(t, r, 200)
		artifact := object(t, r)
		download := call(t, srv.URL, "GET", base+"/artifacts/"+artifact["id"].(string)+"/download", nil, owner, origin)
		expect(t, download, 200)
		if !bytes.Equal(download.body, data) {
			t.Fatal("stored download differs")
		}
		in := projectfiles.Input{AttemptID: []string{"12345678-1234-1234-1234-123456789abc", "22345678-1234-1234-1234-123456789abc"}[i], ArtifactSHA256: artifact["sha256"].(string)}
		receipt, e := projectfiles.Stage(context.Background(), root, in, download.body)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = projectfiles.Verify(context.Background(), root, receipt); e != nil {
			t.Fatal(e)
		}
		payload, e := root.ReadFile(receipt.Candidate() + "/payload/www/index.html")
		if e != nil || string(payload) != "<h1>"+version+"</h1>" {
			t.Fatal("staged content differs", e)
		}
		receipts = append(receipts, receipt)
		request := projectfiles.SwitchRequest{RequestID: []string{"32345678-1234-1234-1234-123456789abc", "42345678-1234-1234-1234-123456789abc"}[i], Owner: scope, ExpectedRevision: int64(i), Action: "activate", Candidate: &receipt}
		if _, e = projectfiles.SwitchRelease(context.Background(), root, request); e != nil {
			t.Fatal(e)
		}
		current, view, e := projectfiles.OpenCurrent(context.Background(), root, scope)
		if e != nil {
			t.Fatal(e)
		}
		payload, e = current.ReadFile("www/index.html")
		current.Close()
		if e != nil || string(payload) != "<h1>"+version+"</h1>" || view.Revision != int64(i+1) {
			t.Fatal("selected content differs", view, e)
		}
	}
	// Both selections preserve v1, allowing an explicit rollback.
	if _, e = projectfiles.Verify(context.Background(), root, receipts[0]); e != nil {
		t.Fatal("v1 overwritten", e)
	}
	rollback := projectfiles.SwitchRequest{RequestID: "52345678-1234-1234-1234-123456789abc", Owner: scope, ExpectedRevision: 2, Action: "rollback"}
	if result, err := projectfiles.SwitchRelease(context.Background(), root, rollback); err != nil || result.Current == nil || *result.Current != receipts[0] || result.Revision != 3 {
		t.Fatal("rollback did not select v1", result, err)
	}
	if e = root.WriteFile(receipts[1].Candidate()+"/payload/www/index.html", []byte("<h1>xx</h1>"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = projectfiles.Verify(context.Background(), root, receipts[1]); !errors.Is(e, projectfiles.ErrIntegrity) {
		t.Fatal("tampered candidate accepted", e)
	}
	rollback.RequestID = "62345678-1234-1234-1234-123456789abc"
	rollback.ExpectedRevision = 3
	if _, err := projectfiles.SwitchRelease(context.Background(), root, rollback); !errors.Is(err, projectfiles.ErrIntegrity) {
		t.Fatal("rollback selected tampered v2", err)
	}
	current, view, e := projectfiles.OpenCurrent(context.Background(), root, scope)
	if e != nil {
		t.Fatal(e)
	}
	payload, e := current.ReadFile("www/index.html")
	current.Close()
	if e != nil || string(payload) != "<h1>v1</h1>" || view.Revision != 3 {
		t.Fatal("failed rollback changed current v1", view, e)
	}
	if _, e = projectfiles.Verify(context.Background(), root, receipts[0]); e != nil {
		t.Fatal("failed v2 affected v1", e)
	}
}
