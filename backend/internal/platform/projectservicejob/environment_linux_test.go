//go:build linux

package projectservicejob

import (
	"context"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectenvironment"
	"testing"
)

func TestServiceEnvironmentPrivateBinding(t *testing.T) {
	root, _, q, _ := fixture(t)
	raw, e := projectenvironment.Encode([]projectenvironment.Variable{{Name: "SECRET", Value: "private value"}})
	if e != nil {
		t.Fatal(e)
	}
	defer clear(raw)
	q.EnvironmentSize = int64(len(raw))
	q.EnvironmentSHA256, _ = projectenvironment.Digest(q.Files.Binding.RequestID, raw)
	name, e := writeEnvironment(context.Background(), root, q, raw)
	if e != nil {
		t.Fatal(e)
	}
	var v Version
	v.Spec.EnvironmentFile = name
	v.Publication.Source.AttemptID = q.Files.Binding.RequestID
	v.EnvironmentSHA256 = q.EnvironmentSHA256
	v.EnvironmentSize = q.EnvironmentSize
	if e = verifyEnvironment(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	if _, e = writeEnvironment(context.Background(), root, q, raw); e == nil {
		t.Fatal("existing environment overwritten")
	}
	if e = os.Chmod(name, 0644); e != nil {
		t.Fatal(e)
	}
	if verifyEnvironment(context.Background(), v) == nil {
		t.Fatal("public environment accepted")
	}
	if e = os.Chmod(name, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Link(name, filepath.Join(root.Name(), "alias")); e != nil {
		t.Fatal(e)
	}
	if verifyEnvironment(context.Background(), v) == nil {
		t.Fatal("multiply-linked environment accepted")
	}
	if e = os.Remove(filepath.Join(root.Name(), "alias")); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(name, []byte("SECRET=\"changed\"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if verifyEnvironment(context.Background(), v) == nil {
		t.Fatal("changed environment accepted")
	}
}
