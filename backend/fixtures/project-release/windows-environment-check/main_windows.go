//go:build windows

// Executes only the environment-package preparation path on the acceptance host.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

type evidence struct {
	Passed                                 bool
	Entry, Kind, ArtifactSHA256, ReaderSID string
	Checks                                 []string
	Error                                  string `json:",omitempty"`
}

func hash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func fixture(python bool, system string) ([]byte, string, error) {
	if python {
		exe, err := os.Executable()
		if err != nil {
			return nil, "", err
		}
		file, err := os.Open(filepath.Join(filepath.Dir(exe), "python-runtime.zip"))
		if err != nil {
			return nil, "", err
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, artifactzip.MaxBytes+1))
		if len(data) > artifactzip.MaxBytes {
			return nil, "", errors.New("runtime too large")
		}
		return data, "python.exe", err
	}
	raw, err := os.ReadFile(filepath.Join(system, "whoami.exe"))
	if err != nil {
		return nil, "", err
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("bin/runtime.exe")
	if err != nil {
		return nil, "", err
	}
	if _, err = w.Write(raw); err != nil {
		return nil, "", err
	}
	if err = z.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), "bin/runtime.exe", nil
}

// Only a direct child successfully created during this invocation is removed.
func newRoot(drive *os.Root, unique, suffix string, create func(string) error) (*os.Root, func() error, error) {
	id, err := uuid.Parse(unique)
	if err != nil || id.String() != unique || suffix != "private" && suffix != "published" {
		return nil, nil, errors.New("invalid fixture path")
	}
	name := "NT-PDR-env-" + unique + "-" + suffix
	absolute := filepath.Join(drive.Name(), name)
	if filepath.Dir(absolute) != drive.Name() || filepath.Base(absolute) != name {
		return nil, nil, errors.New("invalid fixture root")
	}
	if _, err = drive.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("fixture path already occupied")
	}
	if err = create(absolute); err != nil {
		return nil, nil, err
	}
	original, err := drive.Lstat(name)
	if err != nil || !original.IsDir() || original.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("cannot identify fixture directory")
	}
	root, err := drive.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() error {
		if err := root.Close(); err != nil {
			return err
		}
		now, err := drive.Lstat(name)
		if err != nil || !now.IsDir() || !os.SameFile(original, now) {
			return errors.New("fixture cleanup ownership changed")
		}
		return drive.RemoveAll(name)
	}
	return root, cleanup, nil
}
func verify(python bool, r *evidence) (err error) {
	if err = winprivate.RequireLocalSystem(); err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	data, entry, err := fixture(python, system)
	if err != nil {
		return err
	}
	r.Entry = entry
	r.ArtifactSHA256 = hash(data)
	r.Kind = "Windows console PE"
	if python {
		r.Kind = "Python runtime ZIP"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	drive, err := os.OpenRoot(filepath.VolumeName(system) + `\`)
	if err != nil {
		return err
	}
	defer drive.Close()
	unique := uuid.NewString()
	priv, cleanPriv, err := newRoot(drive, unique, "private", winprivate.MachineStore{}.CreateDirectory)
	if err != nil {
		return fmt.Errorf("private root: %w", err)
	}
	defer func() { err = errors.Join(err, cleanPriv()) }()
	public, cleanPublic, err := newRoot(drive, unique, "published", winprivate.CreatePublicationRoot)
	if err != nil {
		return fmt.Errorf("publication root: %w", err)
	}
	defer func() { err = errors.Join(err, cleanPublic()) }()
	owner := projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}
	consumer := projectscm.Identity{ProjectID: owner.ProjectID, UnitID: uuid.NewString(), Name: "runtime-consumer"}
	sid, err := projectscm.ReservedSID(ctx, consumer)
	if err != nil {
		return err
	}
	r.ReaderSID = sid
	scope := job.Scope{Owner: owner, Binding: projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: owner.ProjectID, UnitID: owner.UnitID}, ReaderSID: sid}, Name: "runtime-preparation", PublicationRoot: public.Name(), Account: "LocalService", NativeExecutable: entry, NativeWorkingDirectory: system, RuntimeConsumerUnit: consumer.UnitID, RuntimeConsumerName: consumer.Name}
	if _, err = job.Init(ctx, priv, scope); err != nil {
		return fmt.Errorf("initialize journal: %w", err)
	}
	if err = projectpublish.InitWindows(ctx, public, scope.Binding); err != nil {
		return fmt.Errorf("initialize NTFS: %w", err)
	}
	guard := func(c context.Context) error { return c.Err() }
	var previous job.Request
	for epoch := int64(1); epoch <= 2; epoch++ {
		now := time.Now().UTC()
		f := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: hash([]byte(unique)), RunID: uuid.NewString(), TargetID: owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: owner.RunnerID, LeaseEpoch: epoch}, UnitID: owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.LocalPlatform(), ArtifactSHA256: r.ArtifactSHA256, ArtifactSize: int64(len(data)), IssuedAt: now, Deadline: now.Add(90 * time.Second)}
		q := job.PrepareRequest{Files: f, Program: projectwrapper.Program{Executable: entry, WorkingDirectory: ".", Arguments: []string{}, Environment: []string{}, MaxProcesses: 1}, Health: projectprocess.Health{Kind: "none"}}
		ready, e := job.Prepare(ctx, priv, scope, q, data, guard)
		if e != nil {
			return fmt.Errorf("prepare version %d: %w", epoch, e)
		}
		status, e := job.InspectPreparation(ctx, priv, scope, q.Query(), guard)
		if e != nil {
			return fmt.Errorf("verify version %d: %w", epoch, e)
		}
		receipt, e := job.NewPreparedReceipt(scope, q, ready, status)
		if e != nil || status.ExecutionState != "" {
			return errors.New("invalid ready evidence")
		}
		if _, e = receipt.Execution(q, scope); e == nil {
			return errors.New("preparation enabled SCM")
		}
		again, e := job.Prepare(ctx, priv, scope, q, data, guard)
		if e != nil || again.Desired.Publication != ready.Desired.Publication {
			return errors.New("duplicate preparation changed version")
		}
		if epoch == 2 {
			if previous.Desired.Publication == ready.Desired.Publication {
				return errors.New("later version reused earlier path")
			}
			if _, e = projectpublish.VerifyWindows(ctx, public, previous.Desired.Publication); e != nil {
				return fmt.Errorf("old version integrity: %w", e)
			}
		}
		full := scope.Binding.Directory() + `\` + ready.Desired.Publication.Payload() + `\` + strings.ReplaceAll(entry, "/", `\`)
		stat, e := public.Stat(full)
		if e != nil || !stat.Mode().IsRegular() {
			return errors.New("prepared executable missing")
		}
		previous = ready
		r.Checks = append(r.Checks, fmt.Sprintf("lease %d: verified NTFS ACL, manifest, PE and repeatable ready receipt", epoch))
	}
	journal, err := job.Inspect(ctx, priv, scope)
	if err != nil {
		return err
	}
	if len(journal.Records) != 0 || journal.Epoch != 0 {
		return errors.New("unexpected service execution")
	}
	r.Checks = append(r.Checks, "old version retained; service execution journal empty")
	return nil
}
func main() {
	python := flag.Bool("python", false, "use python-runtime.zip beside this executable")
	flag.Parse()
	r := evidence{Checks: []string{}}
	if err := verify(*python, &r); err != nil {
		r.Error = err.Error()
	} else {
		r.Passed = true
		r.Checks = append(r.Checks, "removed both isolated fixture roots")
	}
	json.NewEncoder(os.Stdout).Encode(r)
	if !r.Passed {
		os.Exit(1)
	}
}
