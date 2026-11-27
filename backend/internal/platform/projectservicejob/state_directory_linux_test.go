//go:build linux

package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectenvironment"
	"testing"
	"time"
)

func TestServiceStateDirectoryEnvironmentAndPreflight(t *testing.T) {
	_, s, q, _ := fixture(t)
	q.Spec.PersistentData = true
	for _, name := range []string{"STATE_DIRECTORY", "APP_DATA"} {
		raw, e := projectenvironment.Encode([]projectenvironment.Variable{{Name: name, Value: "/tmp/other"}})
		if e != nil {
			t.Fatal(e)
		}
		e = checkStateEnvironment(q, raw)
		if (name == "STATE_DIRECTORY") != (e != nil) {
			t.Fatal("reserved environment accepted", name)
		}
	}
	q.Files.IssuedAt = time.Now().UTC()
	q.Files.Deadline = q.Files.IssuedAt.Add(30 * time.Second)
	digest, e := q.Digest(s)
	if e != nil {
		t.Fatal(e)
	}
	scope, _ := s.Digest()
	receipt := PreflightReceipt{Binding: q.Files.Binding, RequestSHA256: digest, ScopeSHA256: scope, ConnectionEpoch: 1, ObservedAt: q.Files.IssuedAt, Ready: true}
	m := PreflightMessage{Type: PreflightStream, ConnectionEpoch: 1, Request: q}
	for _, code := range preflightChecks {
		receipt.Checks = append(receipt.Checks, PreflightCheck{Code: code, Passed: true})
	}
	if receipt.Validate(s, m) == nil {
		t.Fatal("missing data directory check accepted")
	}
	receipt.Checks = append(receipt.Checks, PreflightCheck{Code: "state_directory", Passed: true})
	if e := receipt.Validate(s, m); e != nil {
		t.Fatal(e)
	}
	receipt.Checks[len(receipt.Checks)-1].Passed = false
	if receipt.Validate(s, m) == nil {
		t.Fatal("blocked data directory marked ready")
	}
}
