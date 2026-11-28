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
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (*os.Root, Owner, projectrunner.FileRequest, []byte) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("version-one")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	sum := sha256.Sum256(data)
	o := Owner{uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	now := time.Now().UTC()
	q := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: o.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: o.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: o.RunnerID, LeaseEpoch: 1}, UnitID: o.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "linux", Architecture: runtime.GOARCH}, ArtifactSHA256: hex.EncodeToString(sum[:]), ArtifactSize: int64(len(data)), IssuedAt: now, Deadline: now.Add(2 * time.Minute)}
	name := t.TempDir()
	if err = os.Chmod(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if _, err = Init(context.Background(), root, o); err != nil {
		t.Fatal(err)
	}
	return root, o, q, data
}
func grant(q projectrunner.FileRequest) projectrunner.FileGrant {
	digest, _ := q.Digest()
	return projectrunner.FileGrant{Binding: q.Binding, UnitID: q.UnitID, RequestSHA256: digest, Platform: q.Platform, ExpiresAt: q.Deadline}
}
func TestFileExecutionReplayFencingAndUpgrade(t *testing.T) {
	root, o, q, data := fixture(t)
	ctx := context.Background()
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			r, e := Execute(ctx, root, o, q, grant(q), data)
			if e == nil && (r.State != projectrunner.Succeeded || r.Activation.Revision != 1) {
				e = ErrInvalid
			}
			errs <- e
		}()
	}
	for range 2 {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	view, err := Inspect(ctx, root, o)
	if err != nil || len(view.Records) != 1 {
		t.Fatal(view, err)
	}
	next := q
	next.Binding.RequestID = uuid.NewString()
	next.Binding.RunID = uuid.NewString()
	next.Binding.StepID = uuid.NewString()
	next.ExpectedRevision = 1
	if _, err = Execute(ctx, root, o, next, grant(next), data); !errors.Is(err, ErrConflict) {
		t.Fatal("stale epoch", err)
	}
	next.Binding.LeaseEpoch = 2
	if r, e := Execute(ctx, root, o, next, grant(next), data); e != nil || r.Activation.Revision != 2 {
		t.Fatal(r, e)
	}
	old, e := Execute(ctx, root, o, q, grant(q), data)
	if e != nil || old.Activation.Revision != 1 {
		t.Fatal("historical replay changed", old, e)
	}
	files, e := root.OpenRoot("files")
	if e != nil {
		t.Fatal(e)
	}
	defer files.Close()
	current, v, e := projectfiles.OpenCurrent(ctx, files, o.releaseOwner())
	if e != nil || v.Revision != 2 {
		t.Fatal(v, e)
	}
	defer current.Close()
	got, e := current.ReadFile("index.html")
	if e != nil || string(got) != "version-one" {
		t.Fatal(string(got), e)
	}
	got, e = root.ReadFile("current/index.html")
	if e != nil || string(got) != "version-one" {
		t.Fatal("consumer current path", string(got), e)
	}
}
func TestFileExecutionRejectsBeforeAdmission(t *testing.T) {
	root, o, q, data := fixture(t)
	ctx := context.Background()
	bad := append([]byte{}, data...)
	bad[len(bad)-1] ^= 1
	if _, err := Execute(ctx, root, o, q, grant(q), bad); err == nil {
		t.Fatal("corrupt ZIP accepted")
	}
	other := o
	other.ProjectID = uuid.NewString()
	if _, err := Execute(ctx, root, other, q, grant(q), data); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Execute(canceled, root, o, q, grant(q), data); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	view, err := Inspect(ctx, root, o)
	if err != nil || len(view.Records) != 0 {
		t.Fatal("rejection wrote journal", view, err)
	}
	if err = os.Chmod(filepath.Join(root.Name(), metadataName), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = Execute(ctx, root, o, q, grant(q), data); err == nil {
		t.Fatal("shared journal accepted")
	}
}

type crashFixture struct {
	Owner   Owner
	Request projectrunner.FileRequest
	Data    []byte
}

func TestFileExecutionCrashHelper(t *testing.T) {
	rootPath := os.Getenv("NT_PDR_FILE_JOB_CRASH")
	if rootPath == "" {
		t.Skip("subprocess")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(rootPath), "fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f crashFixture
	if err = json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, err = execute(context.Background(), root, f.Owner, f.Request, grant(f.Request), f.Data, func(phase string) error {
		if phase == os.Getenv("NT_PDR_FILE_JOB_PHASE") {
			return unix.Kill(os.Getpid(), unix.SIGKILL)
		}
		return nil
	})
	t.Fatal("crash helper returned", err)
}
func TestFileExecutionKilledCallerBlocksSuccessors(t *testing.T) {
	for _, phase := range []string{"admitted", "staged", "selected", "activated"} {
		t.Run(phase, func(t *testing.T) {
			_, o, q, data := fixture(t)
			base := t.TempDir()
			name := filepath.Join(base, "job")
			if err := os.Mkdir(name, 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(name)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err = Init(context.Background(), root, o); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(crashFixture{o, q, data})
			if err = os.WriteFile(filepath.Join(base, "fixture.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			life, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(life, exe, "-test.run=^TestFileExecutionCrashHelper$")
			cmd.Env = append(os.Environ(), "NT_PDR_FILE_JOB_CRASH="+name, "NT_PDR_FILE_JOB_PHASE="+phase)
			output, e := cmd.CombinedOutput()
			if e == nil || life.Err() != nil {
				t.Fatal(string(output), e)
			}
			view, e := Inspect(context.Background(), root, o)
			if e != nil || len(view.Records) != 1 || view.Records[0].State != projectrunner.Unknown {
				t.Fatal(view, e, string(output))
			}
			if _, e = Execute(context.Background(), root, o, q, grant(q), data); !errors.Is(e, ErrUnknown) {
				t.Fatal("replayed unknown", e)
			}
			original := q
			q.Binding.RequestID = uuid.NewString()
			q.Binding.LeaseEpoch = 2
			q.ExpectedRevision = 1
			if _, e = Execute(context.Background(), root, o, q, grant(q), data); !errors.Is(e, ErrUnknown) {
				t.Fatal("successor accepted", e)
			}
			if _, e = Confirm(context.Background(), root, o, original); e == nil {
				t.Fatal("read-only confirmation fabricated success")
			}
			recovered, e := ConfirmApplied(context.Background(), root, o, original)
			if phase != "activated" {
				if e == nil {
					t.Fatal("incomplete activation recovered", phase)
				}
				return
			}
			if e != nil || recovered.ConfirmedAt.IsZero() || !recovered.FinishedAt.IsZero() || recovered.Revision != 1 {
				t.Fatal("activation recovery", recovered, e)
			}
			again, e := Confirm(context.Background(), root, o, original)
			if e != nil || again != recovered {
				t.Fatal("unstable durable proof", again, e)
			}
			if _, e = Execute(context.Background(), root, o, q, grant(q), data); e != nil {
				t.Fatal("recovered successor blocked", e)
			}
		})
	}
}
