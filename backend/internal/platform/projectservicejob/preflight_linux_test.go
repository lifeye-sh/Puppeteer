//go:build linux

package projectservicejob

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"
	"time"
)

func TestServicePreflightArtifactAndReceipt(t *testing.T) {
	_, scope, q, _ := fixture(t)
	var b bytes.Buffer
	archive := zip.NewWriter(&b)
	header := &zip.FileHeader{Name: "bin/app", Method: zip.Store}
	header.SetMode(0755)
	f, e := archive.CreateHeader(header)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("fixture")); e != nil {
		t.Fatal(e)
	}
	if e = archive.Close(); e != nil {
		t.Fatal(e)
	}
	data := b.Bytes()
	q.Files.ArtifactSize = int64(len(data))
	q.Files.ArtifactSHA256 = sha(data)
	q.Spec.Executable = scope.PublicationParent + "/current/bin/app"
	q.Spec.WorkingDirectory = scope.PublicationParent + "/current/bin"
	if _, e = artifactPaths(context.Background(), scope, q, data); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*Request){func(r *Request) { r.Spec.Executable = scope.PublicationParent + "/current/missing" }, func(r *Request) { r.Spec.WorkingDirectory = scope.PublicationParent + "/current/bin/app" }, func(r *Request) { r.Spec.Arguments = []string{scope.PublicationParent + "/current/missing.json"} }, func(r *Request) { r.Files.ArtifactSHA256 = "bad" }} {
		bad := q
		change(&bad)
		if _, e = artifactPaths(context.Background(), scope, bad, data); e == nil {
			t.Fatal("invalid artifact prerequisite accepted")
		}
	}
	now := time.Now().UTC()
	q.Files.IssuedAt = now
	q.Files.Deadline = now.Add(30 * time.Second)
	m := PreflightMessage{Type: PreflightStream, ConnectionEpoch: 1, Request: q}
	digest, e := q.Digest(scope)
	if e != nil {
		t.Fatal(e)
	}
	scopeDigest, _ := scope.Digest()
	receipt := PreflightReceipt{Binding: q.Files.Binding, RequestSHA256: digest, ScopeSHA256: scopeDigest, ConnectionEpoch: 1, ObservedAt: now, Checks: []PreflightCheck{}, Ready: true}
	for _, code := range preflightChecks {
		receipt.Checks = append(receipt.Checks, PreflightCheck{Code: code, Passed: true})
	}
	if e = receipt.Validate(scope, m); e != nil {
		t.Fatal(e)
	}
	receipt.Checks[0].Passed = false
	if receipt.Validate(scope, m) == nil {
		t.Fatal("ready without all checks")
	}
	receipt.Ready = false
	if receipt.Validate(scope, m) != nil {
		t.Fatal("valid blocked report")
	}
	receipt.ConnectionEpoch++
	if receipt.Validate(scope, m) == nil {
		t.Fatal("epoch mismatch")
	}
	if m.Fresh(q.Files.Deadline) == nil {
		t.Fatal("expired preflight")
	}
}
