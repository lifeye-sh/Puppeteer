//go:build windows

package projectwindowsjob

import (
	"context"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsPreparationRecoveryReopensTombstoneAndEvidence(t *testing.T) {
	for _, kind := range []string{"not-received", "ready"} {
		t.Run(kind, func(t *testing.T) {
			s, q, data, _, _, d := prepareFixture(t)
			if kind == "not-received" {
				s, q, data, _, _, d = expiredPreparation(t, "unknown")
			}
			root, jobs := userStore(t, s)
			ctx := context.Background()
			lock, err := jobs.tree.Lock(ctx, "execution.lock")
			if err != nil {
				t.Fatal(err)
			}
			store := preparationDisk{jobs.tree, s}
			if kind == "not-received" {
				_, err = abandonPreparation(ctx, s, q.Query(), jobs, store, allow)
			} else {
				_, err = prepare(ctx, s, q, data, jobs, store, d, allow)
			}
			lock.Close()
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := winprivate.OpenUserTree(root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			lock, err = reopened.Lock(ctx, "execution.lock")
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			durable := preparationDisk{reopened, s}
			status, err := inspectPreparation(ctx, s, q.Query(), diskStore{reopened, s}, durable, allow)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "not-received" {
				if status.Phase != "not_received" || status.State != "abandoned" || !status.StartedAt.IsZero() {
					t.Fatal(status)
				}
				next, version := replacementPreparation(s, q)
				d.q = version
				if _, err = prepare(ctx, s, next, data, diskStore{reopened, s}, durable, d, allow); err != nil {
					t.Fatal(err)
				}
			} else if status.State != "ready" || status.ConfigSHA256 != d.q.Desired.ConfigSHA256 || status.ManifestSHA256 != d.q.Desired.Publication.ManifestSHA256 {
				t.Fatal("lost ready evidence", status)
			}
		})
	}
}
