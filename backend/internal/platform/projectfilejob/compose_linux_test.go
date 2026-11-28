//go:build linux

package projectfilejob

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"os"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
)

type testComposeRunner struct {
	unhealthyImage string
	applies        int
	verified       int
	healthy        bool
	previous       *projectcompose.Config
}

func (r *testComposeRunner) Remove(context.Context, projectcompose.Identity, string, projectcompose.Config) error {
	return nil
}
func (r *testComposeRunner) VerifyAbsent(context.Context, projectcompose.Identity, string, projectcompose.Config) error {
	return nil
}
func (r *testComposeRunner) Preflight(context.Context, string, projectcompose.Config, projectprocess.Health) error {
	return nil
}
func (r *testComposeRunner) Apply(ctx context.Context, id projectcompose.Identity, arch string, c projectcompose.Config, prev *projectcompose.Config) (projectcompose.Status, error) {
	r.applies++
	r.previous = prev
	return projectcompose.Status{}, nil
}
func (r *testComposeRunner) VerifyReady(_ context.Context, _ projectcompose.Identity, _ string, c projectcompose.Config, _ projectprocess.Health) error {
	if c.Services[0].Image == r.unhealthyImage {
		return projectcompose.ErrUnhealthy
	}
	r.verified++
	if !r.healthy {
		return projectcompose.ErrUncertain
	}
	return nil
}

func composePayload(t *testing.T, q *projectrunner.FileRequest, version string) []byte {
	t.Helper()
	cfg := projectcompose.Config{Services: []projectcompose.Service{{Name: "web", Image: "docker.io/library/nginx@sha256:" + strings.Repeat(version, 64), UID: 1000, GID: 1000, MemoryMiB: 64, CPUPercent: 100, PIDs: 32, Restart: "no"}}}
	def, err := projectcompose.Render(projectcompose.Identity{ProjectID: q.Binding.ProjectID, UnitID: q.UnitID}, q.Platform.Architecture, cfg)
	if err != nil {
		t.Fatal(err)
	}
	q.Compose = &projectrunner.ComposeBinding{DefinitionSHA256: def.SHA256, Health: projectprocess.Health{Kind: "none"}}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create(projectcompose.ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(w).Encode(cfg); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	q.ArtifactSHA256 = hex.EncodeToString(sum[:])
	q.ArtifactSize = int64(b.Len())
	return b.Bytes()
}

func TestComposeReleaseFencingHealthAndRecovery(t *testing.T) {
	root, o, q, _ := fixture(t)
	data := composePayload(t, &q, "a")
	ctx := context.Background()
	runner := &testComposeRunner{healthy: true}
	if _, err := Execute(ctx, root, o, q, grant(q), data); !errors.Is(err, ErrScope) {
		t.Fatal("file-only unit admitted Compose", err)
	}
	bad := q
	bad.Compose = &projectrunner.ComposeBinding{DefinitionSHA256: strings.Repeat("c", 64), Health: q.Compose.Health}
	if _, err := executeRelease(ctx, root, o, bad, grant(bad), data, runner, nil); err == nil {
		t.Fatal("plan/archive mismatch")
	}
	first, e := executeRelease(ctx, root, o, q, grant(q), data, runner, nil)
	if e != nil || first.State != projectrunner.Succeeded || runner.applies != 1 || runner.previous != nil {
		t.Fatal(first, e, runner)
	}
	_, e = executeRelease(ctx, root, o, q, grant(q), data, runner, nil)
	if e != nil || runner.applies != 1 {
		t.Fatal("repeated Docker mutation", e, runner)
	}
	q.Binding.RequestID = uuid.NewString()
	q.Binding.LeaseEpoch++
	q.ExpectedRevision++
	data = composePayload(t, &q, "b")
	runner.healthy = false
	_, e = executeRelease(ctx, root, o, q, grant(q), data, runner, nil)
	if !errors.Is(e, ErrUnknown) || runner.applies != 2 || runner.previous == nil || !strings.HasSuffix(runner.previous.Services[0].Image, strings.Repeat("a", 64)) {
		t.Fatal(e, runner)
	}
	if _, e = ConfirmApplied(ctx, root, o, q); !errors.Is(e, ErrScope) {
		t.Fatal("file-only confirmation accepted Compose", e)
	}
	if _, e = confirm(ctx, root, o, q, true, runner); e == nil {
		t.Fatal("unhealthy deployment promoted")
	}
	if _, e = executeRelease(ctx, root, o, q, grant(q), data, runner, nil); !errors.Is(e, ErrUnknown) || runner.applies != 2 {
		t.Fatal("unknown dispatch replayed", e)
	}
	runner.healthy = true
	receipt, e := confirm(ctx, root, o, q, true, runner)
	if e != nil || receipt.Revision != 2 || receipt.ConfirmedAt.IsZero() || runner.applies != 2 {
		t.Fatal(receipt, e)
	}
}

func TestFileAndComposeRetainPriorAndRecoverDeferredCleanup(t *testing.T) {
	for _, compose := range []bool{false, true} {
		root, o, q, data := fixture(t)
		var runner composeRunner
		if compose {
			runner = &testComposeRunner{healthy: true}
		}
		q.RetainVersions = 1
		ctx := context.Background()
		var candidates []string
		for i := 0; i < 4; i++ {
			q.ExpectedRevision = int64(i)
			q.Binding.LeaseEpoch = int64(i + 1)
			q.Binding.RequestID = uuid.NewString()
			if compose {
				data = composePayload(t, &q, string(rune('a'+i)))
			}
			record, err := executeRelease(ctx, root, o, q, grant(q), data, runner, nil)
			if err != nil || record.Retention != "complete" {
				t.Fatal(i, record, err)
			}
			candidates = append(candidates, "files/"+record.Candidate.Candidate())
			for n, candidate := range candidates {
				_, err = root.Stat(candidate)
				if n >= i-1 && err != nil || n < i-1 && !os.IsNotExist(err) {
					t.Fatal(n, candidate, err)
				}
			}
		}
		// Leave a previously authorized retirement pending as if interrupted just
		// after directory removal. Increasing the keep count cannot resurrect it.
		dir, err := lock(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		j, err := read(root, o)
		if err != nil {
			t.Fatal(err)
		}
		j.Records[0].Retirement = "retiring"
		if err = save(root, dir, j, false); err != nil {
			t.Fatal(err)
		}
		dir.Close()
		q.ExpectedRevision++
		q.Binding.LeaseEpoch++
		q.Binding.RequestID = uuid.NewString()
		q.RetainVersions = 20
		if _, err = executeRelease(ctx, root, o, q, grant(q), data, runner, nil); err != nil {
			t.Fatal(err)
		}
		view, err := Inspect(ctx, root, o)
		if err != nil || view.Records[0].Retirement != "retired" {
			t.Fatal(view, err)
		}
	}
}

func TestComposeFailedRecoveryAndSubsequentUpgrade(t *testing.T) {
	ctx := context.Background()
	root, o, q, _ := fixture(t)
	runner := &testComposeRunner{healthy: true, unhealthyImage: "docker.io/library/nginx@sha256:" + strings.Repeat("b", 64)}
	lastGood := ""
	for i, version := range []string{"b", "a", "b", "b", "c"} {
		q.Binding.RequestID = uuid.NewString()
		q.ExpectedRevision = int64(i)
		q.Binding.LeaseEpoch = int64(i + 1)
		q.RetainVersions = 1
		data := composePayload(t, &q, version)
		r, e := executeRelease(ctx, root, o, q, grant(q), data, runner, nil)
		if e != nil {
			t.Fatal(i, e)
		}
		receipt, e := r.ResultReceipt()
		if e != nil {
			t.Fatal(i, e)
		}
		if version == "b" {
			if receipt.State != projectrunner.Failed || receipt.CurrentArtifactSHA256 != lastGood {
				t.Fatal(receipt)
			}
			if i == 0 && receipt.Reason != "health_failed_removed" || i > 0 && receipt.Reason != "health_failed_rolled_back" {
				t.Fatal(receipt)
			}
			confirmed, e := confirm(ctx, root, o, q, false, runner)
			if e != nil || confirmed != receipt {
				t.Fatal(i, confirmed, e)
			}
		} else {
			if r.State != projectrunner.Succeeded {
				t.Fatal(r)
			}
			lastGood = q.ArtifactSHA256
		}
	}
}
