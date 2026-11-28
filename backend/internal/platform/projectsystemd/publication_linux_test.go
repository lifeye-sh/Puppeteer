//go:build linux

package projectsystemd

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
)

func TestPublishedCandidateSystemdUpgradeAndRollback(t *testing.T) {
	requireContainer(t)
	ctx := context.Background()
	spec := fixtureSpec()
	spec.Identity.Name = "published"
	spec.Identity.UnitID = "32345678-1234-1234-1234-123456789abc"
	owner := projectfiles.ReleaseOwner{ProjectID: spec.Identity.ProjectID, UnitID: spec.Identity.UnitID}
	account, err := user.Lookup(spec.User)
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroup(spec.Group)
	if err != nil {
		t.Fatal(err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	gid, err := strconv.ParseUint(group.Gid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	binding := projectpublish.Binding{Owner: owner, UID: uint32(uid), GID: uint32(gid)}
	const private = "/opt/nt-pdr-private-publication"
	const public = "/opt/nt-pdr-publication"
	for name, mode := range map[string]os.FileMode{private: 0700, public: 0755} {
		if err = os.Mkdir(name, mode); err != nil {
			t.Fatal(err)
		}
		if err = os.Chmod(name, mode); err != nil {
			t.Fatal(err)
		}
	}
	source, err := os.OpenRoot(private)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err = source.Mkdir("operations", 0700); err != nil {
		t.Fatal(err)
	}
	journal, err := source.OpenRoot("operations")
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if _, err = InitOperations(ctx, journal, spec.Identity); err != nil {
		t.Fatal(err)
	}
	var operationRevision int64
	recorded := func(operation string, previous *Receipt, definition *Spec) (Receipt, error) {
		request := OperationRequest{
			RequestID:  fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 900+operationRevision),
			RunID:      "aaaaaaaa-0000-0000-0000-123456789abc",
			StepID:     fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 1900+operationRevision),
			PlanSHA256: strings.Repeat("a", 64), ExpectedRevision: operationRevision,
			Operation: operation, Previous: previous, Spec: definition,
		}
		record, e := ExecuteRecorded(ctx, journal, spec.Identity, request)
		if e == nil {
			operationRevision++
			// Retry the exact admitted request, including its original revision.
			again, retryErr := ExecuteRecorded(ctx, journal, spec.Identity, request)
			if retryErr != nil || again.Receipt != record.Receipt || again.State != "succeeded" {
				t.Fatal("recorded operation replay", again, retryErr)
			}
		}
		return record.Receipt, e
	}
	parent, err := os.OpenRoot(public)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	published, err := projectpublish.Provision(ctx, parent, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer published.Close()
	if _, err = projectfiles.InitRelease(ctx, source, owner); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	native, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	spec.Arguments = appArgs(port, "from-file")
	var service Receipt
	var previousSpec Spec
	var versions []projectpublish.Receipt
	t.Cleanup(func() {
		if service.valid() {
			Stop(context.Background(), service)
		}
	})
	for i, version := range []string{"v1", "v2", "bad"} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		header := &zip.FileHeader{Name: "app", Method: zip.Deflate}
		header.SetMode(0700)
		w, e := zw.CreateHeader(header)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(native); e != nil {
			t.Fatal(e)
		}
		w, e = zw.Create("version.txt")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(version)); e != nil {
			t.Fatal(e)
		}
		if e = zw.Close(); e != nil {
			t.Fatal(e)
		}
		input := projectfiles.Input{AttemptID: fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 500+i), ArtifactSHA256: digest(buf.Bytes())}
		candidate, e := projectfiles.Stage(ctx, source, input, buf.Bytes())
		if e != nil {
			t.Fatal(e)
		}
		publication, e := projectpublish.Publish(ctx, source, published, binding, candidate)
		if e != nil {
			t.Fatal(e)
		}
		if e = projectpublish.Verify(ctx, published, publication); e != nil {
			t.Fatal(e)
		}
		versions = append(versions, publication)
		if service.valid() {
			if _, e = recorded("stop", &service, nil); e != nil {
				t.Fatal(e)
			}
		}
		request := projectfiles.SwitchRequest{RequestID: fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 600+i), Owner: owner, ExpectedRevision: int64(i), Action: "activate", Candidate: &candidate}
		if _, e = projectfiles.SwitchRelease(ctx, source, request); e != nil {
			t.Fatal(e)
		}
		spec.WorkingDirectory = filepath.Join(published.Name(), publication.Payload())
		spec.Executable = filepath.Join(spec.WorkingDirectory, "app")
		if service.valid() {
			service, e = recorded("replace", &service, &spec)
		} else {
			service, e = recorded("install", nil, &spec)
		}
		if e != nil {
			t.Fatal(e)
		}
		if _, e = recorded("start", &service, nil); e != nil {
			t.Fatal(e)
		}
		if version != "bad" {
			healthyDirectory(t, port, version, spec.WorkingDirectory)
			previousSpec = spec
			continue
		}
		h := projectprocess.Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, Timeout: time.Second, Interval: 50 * time.Millisecond, Attempts: 3}
		if e = projectprocess.WaitHealthy(ctx, h); !errors.Is(e, projectprocess.ErrHealth) {
			t.Fatal("unhealthy publication accepted", e)
		}
		if _, e = recorded("stop", &service, nil); e != nil {
			t.Fatal(e)
		}
		if e = projectpublish.Verify(ctx, published, versions[1]); e != nil {
			t.Fatal(e)
		}
		rollback := projectfiles.SwitchRequest{RequestID: "77777777-0000-0000-0000-123456789abc", Owner: owner, ExpectedRevision: 3, Action: "rollback"}
		if _, e = projectfiles.SwitchRelease(ctx, source, rollback); e != nil {
			t.Fatal(e)
		}
		service, e = recorded("replace", &service, &previousSpec)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = recorded("start", &service, nil); e != nil {
			t.Fatal(e)
		}
		healthyDirectory(t, port, "v2", previousSpec.WorkingDirectory)
	}
	for _, version := range versions {
		if err = projectpublish.Verify(ctx, published, version); err != nil {
			t.Fatal("published bytes changed", err)
		}
		if _, err = projectfiles.Verify(ctx, source, version.Source); err != nil {
			t.Fatal("private candidate changed", err)
		}
	}
	view, err := projectfiles.InspectRelease(ctx, source, owner)
	if err != nil || view.Revision != 4 || view.Current == nil || *view.Current != versions[1].Source {
		t.Fatal("file selector did not restore v2", view, err)
	}
	operations, err := InspectOperations(ctx, journal, spec.Identity)
	if err != nil || operations.Revision != 11 {
		t.Fatal("incomplete service operation history", operations, err)
	}
}
