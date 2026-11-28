//go:build linux

package projectssh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadOnlyHostEvidence(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "real directory")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	q := Request{Protocol: Protocol, QueryID: uuid.NewString(), Snapshot: strings.Repeat("b", 64), Architecture: "amd64", RequiredBytes: 4096, IssuedAt: now, Deadline: now.Add(10 * time.Second)}
	for _, tc := range []struct{ path, status string }{{sub, "present"}, {link, "unavailable"}, {filepath.Join(link, "child"), "unavailable"}, {filepath.Join(sub, "missing"), "missing"}} {
		q.Directory = tc.path
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Serve(context.Background(), bytes.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		var e Evidence
		if err = json.Unmarshal(out.Bytes(), &e); err != nil || !e.Valid(q) || e.Directory != tc.status {
			t.Fatal(e, err)
		}
		if tc.status != "present" && (e.Writable || e.FreeBytes != 0) {
			t.Fatal(e)
		}
		if tc.status == "present" && (!e.Writable || e.FreeBytes <= 0) {
			t.Fatal(e)
		}
		changed := q
		changed.QueryID = uuid.NewString()
		if e.Valid(changed) {
			t.Fatal("replayed receipt")
		}
	}
	entries, err := os.ReadDir(sub)
	if err != nil || len(entries) != 0 {
		t.Fatal("read-only observation created files", entries, err)
	}
	q.Directory = sub
	for _, op := range []func(*Request){func(q *Request) { q.Directory = "/" }, func(q *Request) { q.Directory += "/../sibling" }, func(q *Request) { q.Deadline = q.IssuedAt }, func(q *Request) { q.Deadline = q.IssuedAt.Add(time.Minute) }, func(q *Request) { q.RequiredBytes = -1 }} {
		bad := q
		op(&bad)
		raw, _ := json.Marshal(bad)
		if err := Serve(context.Background(), bytes.NewReader(raw), &bytes.Buffer{}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
}
