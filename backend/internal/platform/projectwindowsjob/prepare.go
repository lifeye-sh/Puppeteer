package projectwindowsjob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwrapper"
)

type PrepareRequest struct {
	RetainVersions int                       `json:"retainVersions,omitempty"`
	Files          projectrunner.FileRequest `json:"files"`
	Program        projectwrapper.Program    `json:"program"`
	Health         projectprocess.Health     `json:"health"`
}

func (q PrepareRequest) Validate(s Scope) error {
	if s.EnvironmentOnly() && (q.RetainVersions != 0 || len(q.Program.Arguments) != 0 || len(q.Program.Environment) != 0) {
		return ErrInvalid
	}
	if q.RetainVersions < 0 || q.RetainVersions > 20 || !serviceFiles(q.Files) {
		return ErrInvalid
	}
	if s.NativeExecutable != "" && (q.Program.Executable != s.NativeExecutable || q.Program.WorkingDirectory != "." || q.Program.MaxProcesses != 1 || len(q.Program.Environment) != 0) {
		return ErrInvalid
	}
	f := q.Files
	if s.Validate() != nil || f.Validate() != nil || f.Platform.OS != "windows" || f.Binding.ProjectID != s.Owner.ProjectID || f.UnitID != s.Owner.UnitID || f.Binding.TargetID != s.Owner.TargetID || f.Binding.RunnerID != s.Owner.RunnerID || q.Program.Validate() != nil || !s.validHealth(q.Health) {
		return ErrInvalid
	}
	return nil
}

// Preparation contains digests and receipts, never program arguments or secret
// environment values. One durable slot fences preparation against deployment.
type Preparation struct {
	Version       int                            `json:"version"`
	Scope         Scope                          `json:"scope"`
	Files         projectrunner.FileRequest      `json:"files"`
	RequestSHA256 string                         `json:"requestSha256"`
	State         string                         `json:"state"`
	Phase         string                         `json:"phase"`
	StartedAt     time.Time                      `json:"startedAt"`
	FinishedAt    *time.Time                     `json:"finishedAt,omitempty"`
	AbandonedAt   *time.Time                     `json:"abandonedAt,omitempty"`
	Candidate     *projectfiles.Receipt          `json:"candidate,omitempty"`
	Publication   *projectpublish.WindowsReceipt `json:"publication,omitempty"`
	Desired       *Version                       `json:"desired,omitempty"`
}

func (p Preparation) validate(s Scope) error {
	if !serviceFiles(p.Files) {
		return ErrInvalid
	}
	f := p.Files
	if p.Version != 1 || p.Scope != s || s.Validate() != nil || f.Validate() != nil || f.Platform.OS != "windows" || f.Binding.ProjectID != s.Owner.ProjectID || f.UnitID != s.Owner.UnitID || f.Binding.TargetID != s.Owner.TargetID || f.Binding.RunnerID != s.Owner.RunnerID || !hashOK(p.RequestSHA256) {
		return ErrInvalid
	}
	// A durable tombstone fences a request that never reached preparation. Do
	// not invent a start time or artifact receipts for work that did not happen.
	if p.Phase == "not_received" {
		if p.State != "abandoned" || !p.StartedAt.IsZero() || p.FinishedAt != nil || p.Candidate != nil || p.Publication != nil || p.Desired != nil || p.AbandonedAt == nil || p.AbandonedAt.Before(f.Deadline) {
			return ErrInvalid
		}
		return nil
	}
	if p.StartedAt.Before(f.IssuedAt) || !p.StartedAt.Before(f.Deadline) {
		return ErrInvalid
	}
	switch p.Phase {
	case "staging":
		if p.Candidate != nil || p.Publication != nil || p.Desired != nil {
			return ErrInvalid
		}
	case "publishing":
		if p.Candidate == nil || p.Publication != nil || p.Desired != nil {
			return ErrInvalid
		}
	case "configuring":
		if p.Candidate == nil || p.Publication == nil || p.Desired != nil {
			return ErrInvalid
		}
	case "complete":
		if p.Candidate == nil || p.Publication == nil || p.Desired == nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if p.Candidate != nil {
		c := p.Candidate
		if c.AttemptID != f.Binding.RequestID || c.ArtifactSHA256 != f.ArtifactSHA256 || !hashOK(c.ManifestSHA256) || c.FileCount < 1 || c.EntryCount < c.FileCount || c.EntryCount > artifactzip.MaxEntries || c.ExpandedSize < 0 || c.ExpandedSize > artifactzip.MaxExpandedBytes {
			return ErrInvalid
		}
	}
	if p.Publication != nil && (p.Publication.Binding != s.Binding || p.Publication.Source != *p.Candidate || !hashOK(p.Publication.ManifestSHA256)) {
		return ErrInvalid
	}
	if p.Desired != nil && (p.Desired.Publication != *p.Publication || p.Desired.validate(s) != nil) {
		return ErrInvalid
	}
	if p.AbandonedAt != nil && p.State != "abandoned" {
		return ErrInvalid
	}
	if p.FinishedAt != nil && (p.Phase != "complete" || p.FinishedAt.Before(p.StartedAt) || !p.FinishedAt.Before(f.Deadline)) {
		return ErrInvalid
	}
	switch p.State {
	case "ready":
		if p.Phase != "complete" || p.FinishedAt == nil || p.FinishedAt.Before(p.StartedAt) || !p.FinishedAt.Before(f.Deadline) {
			return ErrInvalid
		}
	case "preparing", "unknown":
		if p.FinishedAt != nil {
			return ErrInvalid
		}
	case "abandoned":
		if p.AbandonedAt == nil || p.AbandonedAt.Before(f.Deadline) {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

type preparationStore interface {
	loadPreparation() (Preparation, error)
	savePreparation(Preparation) error
}
type preparationDriver interface {
	Check(context.Context) error
	Stage(context.Context, projectfiles.Input, []byte) (projectfiles.Receipt, error)
	Publish(context.Context, projectfiles.Receipt) (projectpublish.WindowsReceipt, error)
	Configure(context.Context, projectpublish.WindowsReceipt, projectwrapper.Program, projectprocess.Health) (Version, error)
	Verify(context.Context, Version) error
}

func prepare(ctx context.Context, s Scope, q PrepareRequest, data []byte, jobs storage, store preparationStore, d preparationDriver, authorize func(context.Context) error) (out Request, err error) {
	if q.Validate(s) != nil || authorize == nil || int64(len(data)) != q.Files.ArtifactSize {
		return out, ErrInvalid
	}
	data = bytes.Clone(data)
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != q.Files.ArtifactSHA256 {
		return out, ErrConflict
	}
	raw, _ := json.Marshal(q)
	if e := json.Unmarshal(raw, &q); e != nil {
		return out, e
	}
	clear(raw)
	life, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	guard := func() error {
		if e := life.Err(); e != nil {
			return e
		}
		if time.Now().UTC().Before(q.Files.IssuedAt) {
			return projectrunner.ErrExpired
		}
		if e := authorize(life); e != nil {
			return e
		}
		return life.Err()
	}
	if err = guard(); err != nil {
		return out, err
	}
	if err = ValidatePayload(life, s, q, data); err != nil {
		return out, err
	}
	j, err := jobs.load()
	if err != nil {
		return out, err
	}
	if err = j.validate(s); err != nil {
		return out, err
	}
	old, loadErr := store.loadPreparation()
	if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
		return out, loadErr
	}
	if loadErr == nil {
		if err = old.validate(s); err != nil {
			return out, err
		}
		if old.Files.Binding.RequestID == q.Files.Binding.RequestID {
			if old.RequestSHA256 != digest(q) {
				return out, ErrConflict
			}
			if old.State != "ready" {
				if old.State == "abandoned" {
					return out, ErrConflict
				}
				return out, ErrUnknown
			}
			if err = d.Verify(life, *old.Desired); err != nil {
				return out, err
			}
			if err = guard(); err != nil {
				return out, err
			}
			return Request{q.Files, *old.Desired}, nil
		}
		if q.Files.Binding.LeaseEpoch <= old.Files.Binding.LeaseEpoch {
			return out, ErrConflict
		}
		if old.State == "abandoned" || s.EnvironmentOnly() && old.State == "ready" {
			if old.Files.ExpectedRevision != int64(len(j.Records)) {
				return out, ErrConflict
			}
		} else {
			if old.State != "ready" || len(j.Records) == 0 {
				return out, ErrUnknown
			}
			last := j.Records[len(j.Records)-1]
			if last.State != projectrunner.Succeeded && last.State != projectrunner.Failed || last.Request.Files != old.Files || !reflect.DeepEqual(last.Request.Desired, *old.Desired) {
				return out, ErrUnknown
			}
		}
	}
	if !j.operationAllowsLease(q.Files.Binding.LeaseEpoch) || q.Files.ExpectedRevision != int64(len(j.Records)) || q.Files.Binding.LeaseEpoch <= j.Epoch {
		return out, ErrConflict
	}
	for _, record := range j.Records {
		if record.Request.Files.Binding.RequestID == q.Files.Binding.RequestID {
			return out, ErrConflict
		}
	}
	if len(j.Records) > 0 {
		last := j.Records[len(j.Records)-1]
		if last.State == projectrunner.Running || last.State == projectrunner.Unknown {
			return out, ErrUnknown
		}
	}
	if err = d.Check(life); err != nil {
		return out, err
	}
	if err = guard(); err != nil {
		return out, err
	}
	p := Preparation{Version: 1, Scope: s, Files: q.Files, RequestSHA256: digest(q), State: "preparing", Phase: "staging", StartedAt: time.Now().UTC()}
	save := func() error {
		if e := p.validate(s); e != nil {
			return e
		}
		return store.savePreparation(p)
	}
	if err = save(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	complete := false
	defer func() {
		if err != nil && !complete {
			p.State = "unknown"
			p.FinishedAt = nil
			err = errors.Join(ErrUnknown, err, save())
		}
	}()
	if err = guard(); err != nil {
		return out, err
	}
	candidate, e := d.Stage(life, projectfiles.Input{AttemptID: q.Files.Binding.RequestID, ArtifactSHA256: q.Files.ArtifactSHA256}, data)
	if e != nil {
		return out, e
	}
	p.Candidate = &candidate
	p.Phase = "publishing"
	if err = guard(); err != nil {
		return out, err
	}
	if err = save(); err != nil {
		return out, err
	}
	if err = guard(); err != nil {
		return out, err
	}
	published, e := d.Publish(life, candidate)
	if e != nil {
		return out, e
	}
	p.Publication = &published
	p.Phase = "configuring"
	if err = guard(); err != nil {
		return out, err
	}
	if err = save(); err != nil {
		return out, err
	}
	if err = guard(); err != nil {
		return out, err
	}
	desired, e := d.Configure(life, published, q.Program, q.Health)
	if e != nil {
		return out, e
	}
	desired.RetainVersions = q.RetainVersions
	p.Desired = &desired
	if s.EnvironmentOnly() {
		if err = d.Verify(life, desired); err != nil {
			p.Desired = nil
			return out, err
		}
	}
	p.Phase = "complete"
	if desired.Health != q.Health {
		return out, ErrConflict
	}
	if err = guard(); err != nil {
		return out, err
	}
	p.State = "ready"
	now := time.Now().UTC()
	p.FinishedAt = &now
	if err = save(); err != nil {
		return out, err
	}
	complete = true
	return Request{q.Files, desired}, nil
}

func preparationAllowsExecution(p Preparation, q Request) error {
	if p.Scope.EnvironmentOnly() {
		return ErrConflict
	}
	if p.State == "abandoned" {
		return ErrConflict
	}
	if p.State != "ready" {
		return ErrUnknown
	}
	if p.Files != q.Files || p.Desired == nil || !reflect.DeepEqual(*p.Desired, q.Desired) {
		return ErrConflict
	}
	return nil
}

// ValidatePayload checks the archive before the coordinator reserves an asset and again on the Agent.
func ValidatePayload(ctx context.Context, s Scope, q PrepareRequest, data []byte) error {
	found, working := false, q.Program.WorkingDirectory == "."
	if _, err := artifactzip.Walk(ctx, data, func(entry artifactzip.Entry, content io.Reader) error {
		if entry.Path == q.Program.Executable && !entry.Directory {
			if s.NativeExecutable != "" {
				if entry.Size < 1 || entry.Size > projectwrapper.MaxExecutableBytes {
					return ErrInvalid
				}
				raw, e := io.ReadAll(io.LimitReader(content, entry.Size+1))
				if e != nil {
					return e
				}
				h := sha256.Sum256(raw)
				if int64(len(raw)) != entry.Size || projectwrapper.ValidateExecutable(raw, hex.EncodeToString(h[:]), q.Files.Platform.Architecture) != nil {
					return ErrInvalid
				}
			}
			found = true
		}
		if entry.Directory && entry.Path == q.Program.WorkingDirectory || strings.HasPrefix(entry.Path, q.Program.WorkingDirectory+"/") {
			working = true
		}
		return nil
	}); err != nil {
		return err
	}
	if !found || !working {
		return ErrInvalid
	}
	return nil
}
