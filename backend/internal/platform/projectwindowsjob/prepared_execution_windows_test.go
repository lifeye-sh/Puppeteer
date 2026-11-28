//go:build windows

package projectwindowsjob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsPreparedExecutionDurableBinding(t *testing.T) {
	s, input, data, _, _, prepDriver := prepareFixture(t)
	root, jobs := userStore(t, s)
	preps := preparationDisk{jobs.tree, s}
	ctx := context.Background()
	lock, err := jobs.tree.Lock(ctx, "execution.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ready, err := prepare(ctx, s, input, data, jobs, preps, prepDriver, allow)
	if err != nil {
		t.Fatal(err)
	}
	q := PreparedExecution{input.Query(), ready.Desired.ConfigSHA256, ready.Desired.Publication.ManifestSHA256}
	d := &fakeDriver{}
	r, err := executePrepared(ctx, s, q, jobs, preps, d, allow)
	if err != nil || r.State != projectrunner.Succeeded {
		t.Fatal(r, err)
	}
	reopened, err := winprivate.OpenUserTree(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	durable := diskStore{reopened, s}
	count := len(d.calls)
	if _, err = executePrepared(ctx, s, q, durable, preparationDisk{reopened, s}, d, allow); err != nil || len(d.calls) != count {
		t.Fatal("reopened execution replay", err)
	}
	r, err = inspectPreparedExecution(ctx, s, q, durable, allow)
	if err != nil || r.PreparationSHA256 != input.Query().RequestSHA256 {
		t.Fatal("preparation binding not durable", err)
	}
	if winprivate.RequireLocalSystem() != nil {
		for _, operation := range []func(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error){ExecutePrepared, InspectPreparedExecution, ResolvePreparedExecution} {
			if _, err = operation(ctx, root, s, q, allow); !errors.Is(err, winprivate.ErrServiceIdentity) {
				t.Fatal("production identity gate", err)
			}
		}
	}
}
