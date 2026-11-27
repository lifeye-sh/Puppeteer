package projectrunner

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func fixture() (Request, Grant, Capability) {
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	r := Request{Binding: Binding{
		Protocol:   Protocol,
		RequestID:  "11111111-1111-4111-8111-111111111111",
		ProjectID:  "22222222-2222-4222-8222-222222222222",
		PlanID:     "33333333-3333-4333-8333-333333333333",
		PlanSHA256: strings.Repeat("a", 64),
		RunID:      "44444444-4444-4444-8444-444444444444",
		TargetID:   "55555555-5555-4555-8555-555555555555",
		StepID:     "66666666-6666-4666-8666-666666666666",
		ActorID:    "77777777-7777-4777-8777-777777777777",
		RunnerID:   "88888888-8888-4888-8888-888888888888", LeaseEpoch: 2,
	}, Operation: ProbeHost, Platform: Platform{"linux", "amd64"}, IssuedAt: now, Deadline: now.Add(time.Minute)}
	digest, _ := r.Digest()
	g := Grant{r.Binding, digest, r.Operation, r.Platform, r.Deadline}
	c := Capability{Protocol, r.Binding.RunnerID, r.Platform, []string{ProbeHost}}
	return r, g, c
}

func successful(r Request) Receipt {
	digest, _ := r.Digest()
	e := &ProbeEvidence{Platform: r.Platform, ServiceManager: "systemd"}
	if r.Platform.OS == "windows" {
		present := false
		e.ServiceManager, e.IISModulePresent = "scm", &present
	}
	return Receipt{Binding: r.Binding, RequestSHA256: digest, State: Succeeded, StartedAt: r.IssuedAt.Add(time.Second), FinishedAt: r.IssuedAt.Add(2 * time.Second), Evidence: e}
}

func encoded(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRoundTripAndCanonicalDigest(t *testing.T) {
	for _, platform := range []Platform{{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		t.Run(platform.OS+platform.Architecture, func(t *testing.T) {
			r, g, c := fixture()
			r.Platform, g.Platform, c.Platform = platform, platform, platform
			g.RequestSHA256, _ = r.Digest()
			decoded, err := DecodeRequest(encoded(t, r))
			if err != nil {
				t.Fatal(err)
			}
			if err = decoded.Authorize(r.IssuedAt, g, c); err != nil {
				t.Fatal(err)
			}
			want, _ := r.Digest()
			got, _ := decoded.Digest()
			if want != got {
				t.Fatal("digest changed on round trip")
			}
			r.IssuedAt = r.IssuedAt.In(time.FixedZone("UTC alias", 0))
			r.Deadline = r.Deadline.In(time.FixedZone("UTC alias", 0))
			got, _ = r.Digest()
			if want != got {
				t.Fatal("equivalent UTC offset changed digest")
			}
			receipt := successful(r)
			if _, err = DecodeReceipt(encoded(t, receipt), decoded); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRequestDecodeRejectsAmbiguousOrUnboundedInput(t *testing.T) {
	r, _, _ := fixture()
	raw := string(encoded(t, r))
	cases := map[string]string{
		"empty": "", "null": "null", "array": "[]", "trailing": raw + "{}",
		"duplicate":         strings.Replace(raw, `"operation":"probe.host"`, `"operation":"probe.host","operation":"probe.host"`, 1),
		"nested duplicate":  strings.Replace(raw, `"leaseEpoch":2`, `"leaseEpoch":2,"leaseEpoch":2`, 1),
		"escaped duplicate": strings.Replace(raw, `"leaseEpoch":2`, `"leaseEpoch":2,"lease\u0045poch":2`, 1),
		"case alias":        strings.Replace(raw, `"leaseEpoch"`, `"LeaseEpoch"`, 1),
		"unknown nested":    strings.Replace(raw, `"leaseEpoch":2`, `"leaseEpoch":2,"password":"fixture-secret"`, 1),
		"script":            strings.Replace(raw, `"operation":"probe.host"`, `"operation":"script.run"`, 1),
		"nil platform":      strings.Replace(raw, `"platform":{"os":"linux","architecture":"amd64"}`, `"platform":null`, 1),
		"fractional epoch":  strings.Replace(raw, `"leaseEpoch":2`, `"leaseEpoch":2.5`, 1),
		"overflow epoch":    strings.Replace(raw, `"leaseEpoch":2`, `"leaseEpoch":9223372036854775808`, 1),
		"utf8":              raw + string([]byte{0xff}), "large": raw + strings.Repeat(" ", MaxMessageBytes),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := DecodeRequest([]byte(input))
			if err == nil || out != (Request{}) {
				t.Fatal("invalid input accepted")
			}
			if strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("error echoes sensitive input")
			}
		})
	}
	// Exact limit is accepted, while one more whitespace byte is rejected.
	padded := append([]byte(raw), bytes.Repeat([]byte(" "), MaxMessageBytes-len(raw))...)
	if _, err := DecodeRequest(padded); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRequest(append(padded, ' ')); err == nil {
		t.Fatal("oversize accepted")
	}
}

func TestScopeAndCapabilityBinding(t *testing.T) {
	r, g, c := fixture()
	now := r.IssuedAt.Add(time.Second)
	mutations := map[string]func(*Grant){
		"project":   func(g *Grant) { g.Binding.ProjectID = r.Binding.TargetID },
		"target":    func(g *Grant) { g.Binding.TargetID = r.Binding.ProjectID },
		"actor":     func(g *Grant) { g.Binding.ActorID = r.Binding.ProjectID },
		"runner":    func(g *Grant) { g.Binding.RunnerID = r.Binding.ProjectID },
		"plan":      func(g *Grant) { g.Binding.PlanID = r.Binding.ProjectID },
		"digest":    func(g *Grant) { g.Binding.PlanSHA256 = strings.Repeat("b", 64) },
		"run":       func(g *Grant) { g.Binding.RunID = r.Binding.ProjectID },
		"step":      func(g *Grant) { g.Binding.StepID = r.Binding.ProjectID },
		"attempt":   func(g *Grant) { g.Binding.RequestID = r.Binding.ProjectID },
		"epoch":     func(g *Grant) { g.Binding.LeaseEpoch++ },
		"operation": func(g *Grant) { g.Operation = "script.run" },
		"platform":  func(g *Grant) { g.Platform.OS = "windows" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			altered := g
			mutate(&altered)
			if !errors.Is(r.Authorize(now, altered, c), ErrDenied) {
				t.Fatal("scope mismatch accepted")
			}
		})
	}
	for _, when := range []time.Time{r.IssuedAt.Add(-time.Nanosecond), r.Deadline, r.Deadline.Add(time.Second)} {
		if !errors.Is(r.Authorize(when, g, c), ErrExpired) {
			t.Fatal("deadline not enforced")
		}
	}
	g.ExpiresAt = r.Deadline.Add(-time.Nanosecond)
	if !errors.Is(r.Authorize(now, g, c), ErrExpired) {
		t.Fatal("request outlives grant")
	}
	_, g, _ = fixture()
	for _, change := range []func(*Capability){
		func(c *Capability) { c.Protocol = "project-runner.v2" }, func(c *Capability) { c.RunnerID = r.Binding.ProjectID },
		func(c *Capability) { c.Platform.OS = "windows" }, func(c *Capability) { c.Operations = nil },
		func(c *Capability) { c.Operations = []string{"script.run"} }, func(c *Capability) { c.Operations = []string{ProbeHost, ProbeHost} },
	} {
		altered := c
		change(&altered)
		if !errors.Is(r.Authorize(now, g, altered), ErrUnsupported) {
			t.Fatal("unsupported capability accepted")
		}
	}
}

func TestReceiptEvidenceCannotBeRebound(t *testing.T) {
	r, _, _ := fixture()
	cases := map[string]func(*Receipt){
		"ack": func(r *Receipt) { r.State = "accepted" }, "running": func(r *Receipt) { r.State = Running },
		"no evidence": func(r *Receipt) { r.Evidence = nil }, "epoch": func(r *Receipt) { r.Binding.LeaseEpoch-- },
		"digest":               func(r *Receipt) { r.RequestSHA256 = strings.Repeat("b", 64) },
		"wrong platform":       func(r *Receipt) { r.Evidence.Platform.OS = "windows" },
		"wrong manager":        func(r *Receipt) { r.Evidence.ServiceManager = "scm" },
		"iis on linux":         func(r *Receipt) { present := true; r.Evidence.IISModulePresent = &present },
		"failed with evidence": func(r *Receipt) { r.State = Failed; r.FailureCode = "probe_failed" },
		"success with failure": func(r *Receipt) { r.FailureCode = "probe_failed" },
		"before issue":         func(rc *Receipt) { rc.StartedAt = r.IssuedAt.Add(-time.Second) },
		"after deadline":       func(rc *Receipt) { rc.FinishedAt = r.Deadline },
		"negative duration":    func(rc *Receipt) { rc.FinishedAt = r.IssuedAt },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rc := successful(r)
			mutate(&rc)
			if _, err := DecodeReceipt(encoded(t, rc), r); err == nil {
				t.Fatal("invalid result accepted")
			}
		})
	}
	for _, code := range []string{"probe_failed", "permission_denied", "unsupported"} {
		rc := successful(r)
		rc.State, rc.FailureCode, rc.Evidence = Failed, code, nil
		if err := rc.Validate(r); err != nil {
			t.Fatal(err)
		}
	}
	// Changing any typed request field invalidates its otherwise matching receipt.
	rc := successful(r)
	r.Deadline = r.Deadline.Add(time.Second)
	if !errors.Is(rc.Validate(r), ErrDenied) {
		t.Fatal("receipt rebound to changed deadline")
	}
}

func TestAttemptDoesNotRetryOrInventCancellation(t *testing.T) {
	r, g, c := fixture()
	now := r.IssuedAt.Add(time.Second)
	a, err := NewAttempt(r)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := a.Cancel(now)
	if err != nil || cancelled.State() != Cancelled || cancelled.BlocksConflictingWork() {
		t.Fatal("queued cancel")
	}
	if _, err = cancelled.Begin(now, g, c); err == nil {
		t.Fatal("cancelled attempt restarted")
	}
	a, err = a.Begin(now, g, c)
	if err != nil || !a.BlocksConflictingWork() {
		t.Fatal("begin", err)
	}
	if _, err = a.Begin(now, g, c); err == nil {
		t.Fatal("duplicate dispatch")
	}
	for _, lost := range []func(time.Time) (Attempt, error){a.Cancel, a.Lost} {
		unknown, err := lost(now.Add(time.Second))
		if err != nil || !unknown.RequiresReconciliation() || !unknown.BlocksConflictingWork() {
			t.Fatal("lost result released conflict")
		}
		if _, err = unknown.Begin(now, g, c); err == nil {
			t.Fatal("unknown requeued")
		}
		if _, err = unknown.Complete(now.Add(3*time.Second), g, c, successful(r)); err == nil {
			t.Fatal("late receipt overwrote unknown")
		}
	}
	done, err := a.Complete(now.Add(time.Second), g, c, successful(r))
	if err != nil || done.State() != Succeeded || done.BlocksConflictingWork() || !digestPattern.MatchString(done.ResultSHA256()) {
		t.Fatal("complete", err)
	}
	if _, err = done.Complete(now.Add(time.Second), g, c, successful(r)); err == nil {
		t.Fatal("terminal result overwritten")
	}
	if _, err = done.Lost(now.Add(time.Second)); err == nil {
		t.Fatal("terminal result lost")
	}
	stale := g
	stale.Binding.LeaseEpoch++
	if unchanged, err := a.Complete(now.Add(time.Second), stale, c, successful(r)); err == nil || unchanged != a {
		t.Fatal("old epoch completed")
	}
	if unchanged, err := a.Complete(r.Deadline, g, c, successful(r)); err == nil || unchanged != a {
		t.Fatal("expired receipt accepted")
	}
	if unchanged, err := a.Complete(now, g, c, successful(r)); err == nil || unchanged != a {
		t.Fatal("future receipt accepted")
	}
}

func TestInvalidRequestAndFailureTransitions(t *testing.T) {
	r, g, c := fixture()
	for name, mutate := range map[string]func(*Request){
		"protocol":       func(r *Request) { r.Binding.Protocol = "nt-agent.v1" },
		"zero epoch":     func(r *Request) { r.Binding.LeaseEpoch = 0 },
		"negative epoch": func(r *Request) { r.Binding.LeaseEpoch = -1 },
		"nil id":         func(r *Request) { r.Binding.TargetID = "00000000-0000-0000-0000-000000000000" },
		"missing id":     func(r *Request) { r.Binding.RunID = "" },
		"invalid digest": func(r *Request) { r.Binding.PlanSHA256 = strings.Repeat("X", 64) },
		"platform":       func(r *Request) { r.Platform.OS = "darwin" },
		"architecture":   func(r *Request) { r.Platform.Architecture = "x64" },
		"zero date":      func(r *Request) { r.IssuedAt = time.Time{} },
		"local offset":   func(r *Request) { r.IssuedAt = r.IssuedAt.In(time.FixedZone("+08", 8*3600)) },
		"equal deadline": func(r *Request) { r.Deadline = r.IssuedAt },
		"long deadline":  func(r *Request) { r.Deadline = r.IssuedAt.Add(MaxProbeDuration + time.Nanosecond) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := r
			mutate(&bad)
			if _, err := NewAttempt(bad); err == nil {
				t.Fatal("invalid attempt")
			}
			if _, err := DecodeRequest(encoded(t, bad)); err == nil {
				t.Fatal("invalid wire request")
			}
		})
	}
	changed := r
	changed.Deadline = changed.Deadline.Add(-time.Second)
	if !errors.Is(changed.Authorize(r.IssuedAt, g, c), ErrDenied) {
		t.Fatal("grant did not bind exact deadline")
	}
	a, _ := NewAttempt(r)
	if _, err := a.Cancel(r.IssuedAt.Add(-time.Second)); err == nil {
		t.Fatal("time reversal accepted")
	}
	denied := g
	denied.Binding.ActorID = r.Binding.ProjectID
	if unchanged, err := a.Begin(r.IssuedAt, denied, c); err == nil || unchanged != a {
		t.Fatal("unauthorized attempt changed")
	}
	a, _ = a.Begin(r.IssuedAt.Add(time.Second), g, c)
	if _, err := a.Lost(r.IssuedAt); err == nil {
		t.Fatal("loss before dispatch")
	}
	rc := successful(r)
	rc.State, rc.FailureCode, rc.Evidence = Failed, "permission_denied", nil
	done, err := a.Complete(r.IssuedAt.Add(2*time.Second), g, c, rc)
	if err != nil || done.State() != Failed || done.Reason() != "permission_denied" || done.RequiresReconciliation() || done.BlocksConflictingWork() {
		t.Fatal("confirmed failure", err)
	}
	if done.Request() != r || !done.StartedAt().Equal(r.IssuedAt.Add(time.Second)) || !done.EndedAt().Equal(r.IssuedAt.Add(2*time.Second)) {
		t.Fatal("lost evidence timestamps")
	}
	rc.FailureCode = "fixture-secret-from-remote-error"
	if err := rc.Validate(r); err == nil || strings.Contains(err.Error(), rc.FailureCode) {
		t.Fatal("unbounded failure reason accepted or echoed")
	}
}

func TestReceiptStrictDecodeAndWindowsEvidence(t *testing.T) {
	r, _, _ := fixture()
	r.Platform.OS = "windows"
	rc := successful(r)
	if _, err := DecodeReceipt(encoded(t, rc), r); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Receipt){
		func(r *Receipt) { r.Evidence.IISModulePresent = nil },
		func(r *Receipt) { r.Evidence.ServiceManager = "systemd" },
	} {
		bad := successful(r)
		mutate(&bad)
		if err := bad.Validate(r); err == nil {
			t.Fatal("invalid Windows evidence")
		}
	}
	raw := string(encoded(t, rc))
	for _, input := range []string{
		strings.Replace(raw, `"iisModulePresent":false`, `"iisModulePresent":false,"iisModulePresent":true`, 1),
		strings.Replace(raw, `"iisModulePresent":false`, `"iisModulePresent":null`, 1),
		strings.Replace(raw, `"iisModulePresent":false`, `"iisModulePresent":"false"`, 1),
		strings.Replace(raw, `"state":"succeeded"`, `"state":"succeeded","exitCode":0`, 1),
		raw + strings.Repeat(" ", MaxMessageBytes),
	} {
		if _, err := DecodeReceipt([]byte(input), r); err == nil {
			t.Fatal("ambiguous receipt accepted")
		}
	}
}

func FuzzDecodeReceipt(f *testing.F) {
	r, _, _ := fixture()
	raw, _ := json.Marshal(successful(r))
	f.Add(raw)
	f.Add([]byte(`{"state":"accepted"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		rc, err := DecodeReceipt(raw, r)
		if err != nil {
			return
		}
		round, err := DecodeReceipt(encoded(t, rc), r)
		if err != nil {
			t.Fatal(err)
		}
		if receiptDigest(rc) != receiptDigest(round) {
			t.Fatal("unstable receipt")
		}
	})
}

func FuzzDecodeRequest(f *testing.F) {
	r, _, _ := fixture()
	raw, _ := json.Marshal(r)
	f.Add(raw)
	f.Add([]byte(`{"binding":null}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		r, err := DecodeRequest(raw)
		if err != nil {
			return
		}
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		round, err := DecodeRequest(encoded(t, r))
		if err != nil {
			t.Fatal(err)
		}
		a, _ := r.Digest()
		b, _ := round.Digest()
		if a != b {
			t.Fatal("unstable canonical request")
		}
	})
}
