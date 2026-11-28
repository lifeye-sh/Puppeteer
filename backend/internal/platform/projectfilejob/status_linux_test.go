//go:build linux

package projectfilejob

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"testing"
	"testing/synctest"
	"time"
)

func TestConfirmRequiresCurrentIntactPayload(t *testing.T) {
	ctx := context.Background()
	root, o, q, data := fixture(t)
	if _, err := Confirm(ctx, root, o, q); err == nil {
		t.Fatal("empty journal confirmed")
	}
	if _, err := Execute(ctx, root, o, q, grant(q), data); err != nil {
		t.Fatal(err)
	}
	got, err := Confirm(ctx, root, o, q)
	if err != nil || got.Revision != 1 || got.Validate(q) != nil {
		t.Fatal(got, err)
	}
	other := q
	other.Binding.RequestID = uuid.NewString()
	if _, err = Confirm(ctx, root, o, other); err == nil {
		t.Fatal("foreign request confirmed")
	}
	target, err := root.Readlink("current")
	if err != nil {
		t.Fatal(err)
	}
	if err = root.Remove("current"); err != nil {
		t.Fatal(err)
	}
	if err = root.Symlink("files/nonexistent/payload", "current"); err != nil {
		t.Fatal(err)
	}
	if _, err = Confirm(ctx, root, o, q); err == nil {
		t.Fatal("changed consumer link confirmed")
	}
	if err = root.Remove("current"); err != nil {
		t.Fatal(err)
	}
	if err = root.Symlink(target, "current"); err != nil {
		t.Fatal(err)
	}
	f, err := root.OpenFile("current/index.html", os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("tampered")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = Confirm(ctx, root, o, q); err == nil {
		t.Fatal("tampered payload confirmed")
	}
	view, err := Inspect(ctx, root, o)
	if err != nil || len(view.Records) != 1 || view.Records[0].State != projectrunner.Succeeded {
		t.Fatal("confirmation mutated history", view, err)
	}
}

func TestConfirmAppliedAfterExpiredLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		root, o, q, data := fixture(t)
		lostJournal := errors.New("lost final journal save")
		_, err := execute(ctx, root, o, q, grant(q), data, func(phase string) error {
			if phase == "activated" {
				return lostJournal
			}
			return nil
		})
		if !errors.Is(err, ErrUnknown) || !errors.Is(err, lostJournal) {
			t.Fatal(err)
		}
		time.Sleep(time.Until(q.Deadline) + 10*time.Millisecond)
		got, err := ConfirmApplied(ctx, root, o, q)
		if err != nil || !got.ConfirmedAt.After(q.Deadline) || !got.FinishedAt.IsZero() {
			t.Fatal(got, err)
		}
		if _, err = Execute(ctx, root, o, q, grant(q), data); err == nil {
			t.Fatal("expired lease replay accepted")
		}
		f, err := root.OpenFile("current/index.html", os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString("tampered"); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = ConfirmApplied(ctx, root, o, q); err == nil {
			t.Fatal("changed payload confirmed")
		}
	})
}
