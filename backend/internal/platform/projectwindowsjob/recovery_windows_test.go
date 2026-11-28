//go:build windows

package projectwindowsjob

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsExecutionResolutionDurabilityAndIdentityGate(t *testing.T) {
	s, q, memory, d := interruptedExecution(t)
	root, store := userStore(t, s)
	view, e := memory.load()
	if e != nil {
		t.Fatal(e)
	}
	lock, e := store.tree.Lock(context.Background(), "execution.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if e = store.save(view); e != nil {
		t.Fatal(e)
	}
	resolved, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow)
	if e != nil || resolved.State != projectrunner.Failed || resolved.Resolution == nil {
		t.Fatal(resolved, e)
	}
	reopened, e := winprivate.OpenUserTree(root)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	durable := diskStore{reopened, s}
	count := len(d.calls)
	repeated, e := recoverExecution(context.Background(), s, q.Query(), durable, d, allow)
	if e != nil || repeated.Resolution == nil || !repeated.Resolution.At.Equal(resolved.Resolution.At) || len(d.calls) != count {
		t.Fatal("durable resolution replay", repeated, e)
	}
	if winprivate.RequireLocalSystem() != nil {
		if _, e = ResolveInterruptedExecution(context.Background(), root, s, q.Query(), allow); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production recovery gate", e)
		}
	}
}
