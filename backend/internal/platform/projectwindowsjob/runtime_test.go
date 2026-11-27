package projectwindowsjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectscm"
)

func TestWindowsLogReceiptWireFormat(t *testing.T) {
	s, _, q, jobs, preps := preparedFixture(t)
	r, e := executePrepared(context.Background(), s, q, jobs, preps, &fakeDriver{}, allow)
	if e != nil {
		t.Fatal(e)
	}
	m := executionMessage(s, q, OutputStream)
	for _, body := range []string{"", "x", "当前输出\n", strings.Repeat("<", 4096)} {
		r.Output = &ServiceOutput{Body: []byte(body), ProcessID: 123}
		receipt, e := NewExecutionReceipt(s, m, r, time.Now().UTC())
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(receipt)
		if e != nil {
			t.Fatal(e)
		}
		decoded, e := DecodeExecutionReceipt(raw, s, m)
		if e != nil || decoded.Output == nil || string(decoded.Output.Body) != body {
			t.Fatal("log wire round trip", e)
		}
		if body == "x" {
			for _, bad := range []string{"[120]", "null", `"eB=="`, `"eA==\n"`, `"eA"`} {
				if _, e := DecodeExecutionReceipt(bytes.Replace(raw, []byte(`"eA=="`), []byte(bad), 1), s, m); e == nil {
					t.Fatal("accepted noncanonical log body", bad)
				}
			}
		}
	}
}

func TestRuntimeObservesCurrentServiceWithoutChangingRelease(t *testing.T) {
	s, _, q, jobs, preps := preparedFixture(t)
	ctx := context.Background()
	r, err := executePrepared(ctx, s, q, jobs, preps, &fakeDriver{}, allow)
	if err != nil {
		t.Fatal(err)
	}
	snapshots := jobs.saves
	d := &fakeRecovery{version: r.Installed, snapshot: projectscm.Snapshot{State: "running", ProcessID: 123}}
	m := executionMessage(s, q, ExecutionRuntimeStream)
	got, err := observeRuntime(ctx, s, q, jobs, d, allow)
	if err != nil || got.Runtime == nil || got.Runtime.Health != "healthy" || got.Runtime.ProcessID != 123 {
		t.Fatal(got.Runtime, err)
	}
	receipt, err := NewExecutionReceipt(s, m, got, time.Now().UTC())
	if err != nil || receipt.Runtime.Integrity != "verified" {
		t.Fatal(receipt.Runtime, err)
	}
	if _, err := NewExecutionReceipt(s, executionMessage(s, q, ExecutionStatusStream), got, time.Now().UTC()); err == nil {
		t.Fatal("runtime observation accepted as historical receipt")
	}
	d.healthErr = projectprocess.ErrHealth
	got, err = observeRuntime(ctx, s, q, jobs, d, allow)
	if err != nil || got.Runtime.Health != "unhealthy" {
		t.Fatal(got.Runtime, err)
	}
	d.after = func(name string) {
		if name == "health" {
			d.snapshot.ProcessID++
		}
	}
	if _, err = observeRuntime(ctx, s, q, jobs, d, allow); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted process change", err)
	}
	d.after = nil
	d.version = nil
	got, err = observeRuntime(ctx, s, q, jobs, d, allow)
	if err != nil || got.Runtime.State != "absent" {
		t.Fatal(got.Runtime, err)
	}
	if snapshots != jobs.saves {
		t.Fatal("read-only observation changed journal")
	}
}
