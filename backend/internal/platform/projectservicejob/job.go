// Package projectservicejob composes durable application publication, an owned
// service definition and health-gated replacement. Inputs are authenticated by
// the caller; this package never grants remote deployment permission.
package projectservicejob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strings"
	"time"
)

var (
	ErrInvalid     = errors.New("invalid service deployment journal or request")
	ErrScope       = errors.New("service deployment is outside local authorization")
	ErrConflict    = errors.New("service deployment revision or identity changed")
	ErrUnknown     = errors.New("service deployment requires reconciliation")
	ErrUnsupported = errors.New("service deployment requires Linux systemd")
)

const maxRecords = 128
const maxJournalBytes = 8 << 20

type Scope struct {
	EnvironmentOnly   bool                 `json:"environmentOnly,omitempty"`
	Owner             projectfilejob.Owner `json:"owner"`
	PublicationParent string               `json:"publicationParent"`
	Name              string               `json:"name"`
	User              string               `json:"user"`
	Group             string               `json:"group"`
	UID               uint32               `json:"uid"`
	GID               uint32               `json:"gid"`
}

// Files supplies the immutable artifact and original lease binding. Directory
// and process paths are logical inputs; Prepare replaces only the exact
// "<publicationParent>/current" path prefix with the immutable published path.
type Request struct {
	EnvironmentOnly   bool                      `json:"environmentOnly,omitempty"`
	RetainVersions    int                       `json:"retainVersions,omitempty"`
	Files             projectrunner.FileRequest `json:"files"`
	Spec              projectsystemd.Spec       `json:"spec"`
	Health            projectprocess.Health     `json:"health"`
	Enabled           bool                      `json:"enabled"`
	EnvironmentSHA256 string                    `json:"environmentSha256,omitempty"`
	EnvironmentSize   int64                     `json:"environmentSize,omitempty"`
}
type Version struct {
	Spec              projectsystemd.Spec    `json:"spec"`
	Definition        projectsystemd.Receipt `json:"definition"`
	Publication       projectpublish.Receipt `json:"publication"`
	Health            projectprocess.Health  `json:"health"`
	Enabled           bool                   `json:"enabled"`
	EnvironmentSHA256 string                 `json:"environmentSha256,omitempty"`
	EnvironmentSize   int64                  `json:"environmentSize,omitempty"`
}
type Step struct {
	Name       string     `json:"name"`
	State      string     `json:"state"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}
type Record struct {
	Retention     string              `json:"retention,omitempty"`
	Request       Request             `json:"request"`
	RequestSHA256 string              `json:"requestSha256"`
	State         projectrunner.State `json:"state"`
	Revision      int64               `json:"revision"`
	Steps         []Step              `json:"steps"`
	Desired       *Version            `json:"desired,omitempty"`
	Installed     *Version            `json:"installed,omitempty"`
	Current       *Version            `json:"current,omitempty"`
	Reason        string              `json:"reason"`
	StartedAt     time.Time           `json:"startedAt"`
	FinishedAt    *time.Time          `json:"finishedAt,omitempty"`
}
type View struct {
	OperationRevision int64             `json:"operationRevision,omitempty"`
	Operations        []OperationRecord `json:"operations,omitempty"`
	PendingPrune      []Version         `json:"pendingPrune,omitempty"`
	PrunedIDs         []string          `json:"prunedIds,omitempty"`
	Scope             Scope             `json:"scope"`
	Revision          int64             `json:"revision"`
	Epoch             int64             `json:"epoch"`
	Records           []Record          `json:"records"`
}
type journal struct {
	Version int `json:"version"`
	View
}

func (s Scope) identity() projectsystemd.Identity {
	return projectsystemd.Identity{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID, Name: s.Name}
}
func (s Scope) binding() projectpublish.Binding {
	return projectpublish.Binding{Owner: projectfiles.ReleaseOwner{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID}, UID: s.UID, GID: s.GID}
}
func (s Scope) valid() bool {
	return projectreleaseID(s.Owner.ProjectID) && projectreleaseID(s.Owner.UnitID) && projectreleaseID(s.Owner.TargetID) && projectreleaseID(s.Owner.RunnerID) && s.UID > 0 && s.GID > 0 && s.UID < 1<<31 && s.GID < 1<<31 && s.User != "" && s.Group != "" && s.User != "root" && s.Group != "root" && path.IsAbs(s.PublicationParent) && path.Clean(s.PublicationParent) == s.PublicationParent && s.PublicationParent != "/" && !strings.ContainsAny(s.PublicationParent, "\x00\\")
}
func projectreleaseID(s string) bool {
	return projectrunner.FileUnitCapability{ProjectID: s, UnitID: s, DirectorySHA256: strings.Repeat("a", 64)}.Valid()
}
func (r Request) Validate(s Scope) error {
	q := r.Files
	b := q.Binding
	if !s.valid() || q.Compose != nil || q.RetainVersions != 0 || q.Validate() != nil || q.Platform.OS != "linux" || b.ProjectID != s.Owner.ProjectID || q.UnitID != s.Owner.UnitID || b.TargetID != s.Owner.TargetID || b.RunnerID != s.Owner.RunnerID || r.Spec.Identity != s.identity() || r.Spec.User != s.User || r.Spec.Group != s.Group {
		return ErrScope
	}
	if r.EnvironmentOnly != s.EnvironmentOnly || r.EnvironmentOnly && (r.RetainVersions != 0 || r.Spec.PersistentData || r.Enabled || r.Health.Kind != "none" || len(r.Spec.Arguments) != 0 || r.EnvironmentSize != 0 || !strings.HasPrefix(r.Spec.Executable, s.PublicationParent+"/current/")) {
		return ErrScope
	}
	if r.Spec.Arguments == nil || r.Spec.EnvironmentFile != "" || !environmentBinding(r.EnvironmentSHA256, r.EnvironmentSize) {
		return ErrInvalid
	}
	if r.RetainVersions < 0 || r.RetainVersions > 20 {
		return ErrInvalid
	}
	if _, err := projectsystemd.Render(r.Spec); err != nil {
		return err
	}
	prefix := s.PublicationParent + "/current"
	if r.Spec.WorkingDirectory != prefix && !strings.HasPrefix(r.Spec.WorkingDirectory, prefix+"/") {
		return ErrScope
	}
	if r.Health.Kind == "none" {
		if r.Health != (projectprocess.Health{Kind: "none"}) {
			return ErrInvalid
		}
	} else if r.Health.Validate() != nil {
		return ErrInvalid
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 12<<10 {
		return ErrInvalid
	}
	return nil
}
func (r Request) Digest(s Scope) (string, error) {
	if err := r.Validate(s); err != nil {
		return "", err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
func (r Request) PreparedExecutable(s Scope) string {
	if !s.EnvironmentOnly || r.Validate(s) != nil {
		return ""
	}
	receipt := projectpublish.Receipt{Source: projectfiles.Receipt{Input: projectfiles.Input{AttemptID: r.Files.Binding.RequestID}}}
	return path.Join(s.PublicationParent, s.binding().Directory(), receipt.Payload(), strings.TrimPrefix(r.Spec.Executable, s.PublicationParent+"/current/"))
}
func (v Version) valid(s Scope) bool {
	d, err := projectsystemd.Render(v.Spec)
	if err != nil || d.Receipt != v.Definition || v.Spec.Identity != s.identity() || v.Spec.User != s.User || v.Spec.Group != s.Group || v.Publication.Binding != s.binding() || !projectreleaseID(v.Publication.Source.AttemptID) {
		return false
	}
	if !environmentBinding(v.EnvironmentSHA256, v.EnvironmentSize) {
		return false
	}
	if v.EnvironmentSize == 0 && v.Spec.EnvironmentFile != "" || v.EnvironmentSize > 0 && path.Base(v.Spec.EnvironmentFile) != "environment-"+v.Publication.Source.AttemptID+".env" {
		return false
	}
	base := path.Join(s.PublicationParent, s.binding().Directory(), v.Publication.Payload())
	return v.Spec.WorkingDirectory == base || strings.HasPrefix(v.Spec.WorkingDirectory, base+"/")
}
func (j journal) validate(s Scope) error {
	if !s.valid() || j.Version != 1 || j.Scope != s || j.Records == nil || len(j.Records) > maxRecords || j.Revision != int64(len(j.Records)) {
		return ErrInvalid
	}
	if e := j.validateRetention(s); e != nil {
		return e
	}
	var epoch int64
	seen := map[string]bool{}
	for i, r := range j.Records {
		digest, err := r.Request.Digest(s)
		q := r.Request.Files
		if !validRetention(r.Retention, r.Request.RetainVersions, r.State) {
			return ErrInvalid
		}
		if err != nil || r.RequestSHA256 != digest || q.ExpectedRevision != int64(i) || r.Revision != int64(i+1) || q.Binding.LeaseEpoch <= epoch || seen[q.Binding.RequestID] || r.StartedAt.Before(q.IssuedAt) || !r.StartedAt.Before(q.Deadline) || len(r.Steps) > 16 {
			return ErrInvalid
		}
		seen[q.Binding.RequestID] = true
		epoch = q.Binding.LeaseEpoch
		for _, v := range []*Version{r.Desired, r.Installed, r.Current} {
			if v != nil && !v.valid(s) {
				return ErrInvalid
			}
		}
		if r.Desired != nil && (r.Desired.EnvironmentSHA256 != r.Request.EnvironmentSHA256 || r.Desired.EnvironmentSize != r.Request.EnvironmentSize) {
			return ErrInvalid
		}
		if r.Desired != nil && (r.Desired.Publication.Source.AttemptID != q.Binding.RequestID || r.Desired.Publication.Source.ArtifactSHA256 != q.ArtifactSHA256) {
			return ErrInvalid
		}
		for n, step := range r.Steps {
			if step.Name == "" || step.StartedAt.Before(r.StartedAt) || step.FinishedAt != nil && step.FinishedAt.Before(step.StartedAt) || step.FinishedAt == nil && n != len(r.Steps)-1 {
				return ErrInvalid
			}
			if step.FinishedAt == nil {
				if step.State != "running" {
					return ErrInvalid
				}
			} else if step.State != "succeeded" && step.State != "failed" {
				return ErrInvalid
			}
		}
		switch r.State {
		case projectrunner.Succeeded:
			if s.EnvironmentOnly {
				if r.Desired == nil || r.Installed != nil || r.Current != nil || r.Reason != "" {
					return ErrInvalid
				}
				if _, err := r.Receipt(s); err != nil {
					return err
				}
				continue
			}
			if r.Desired == nil || r.Installed == nil || r.Current == nil || r.Desired.Definition != r.Current.Definition || r.Installed.Definition != r.Current.Definition || r.Reason != "" || r.FinishedAt == nil || !r.FinishedAt.Before(q.Deadline) {
				return ErrInvalid
			}
		case projectrunner.Failed:
			if r.Desired == nil || r.Installed == nil || r.FinishedAt == nil || !r.FinishedAt.Before(q.Deadline) || r.Reason != "health_failed_stopped" && r.Reason != "health_failed_rolled_back" {
				return ErrInvalid
			}
			if (r.Reason == "health_failed_stopped") != (r.Current == nil) || r.Current != nil && r.Installed.Definition != r.Current.Definition {
				return ErrInvalid
			}
		case projectrunner.Running, projectrunner.Unknown:
			if i != len(j.Records)-1 || r.FinishedAt != nil {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
	}
	epoch, err := j.validateOperations(s, epoch, seen)
	if err != nil {
		return err
	}
	if epoch != j.Epoch {
		return ErrInvalid
	}
	return nil
}

type driver interface {
	Prepare(context.Context, *os.Root, Scope, Request, []byte) (Version, error)
	Verify(context.Context, Scope, Version) error
	Install(context.Context, projectsystemd.Spec) (projectsystemd.Receipt, error)
	Replace(context.Context, projectsystemd.Receipt, projectsystemd.Spec) (projectsystemd.Receipt, error)
	Start(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error)
	Stop(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error)
	Enable(context.Context, projectsystemd.Receipt, bool) (projectsystemd.Snapshot, error)
	Health(context.Context, Version) error
}

// authorize must recheck the caller's current execution lease and permissions.
// It is called before each effect and terminal commit, in addition to context
// cancellation. Unknown records are never automatically resumed.
func Execute(ctx context.Context, root *os.Root, s Scope, q Request, data []byte, authorize func(context.Context) error) (Record, error) {
	return ExecuteWithEnvironment(ctx, root, s, q, data, nil, authorize)
}
func environmentBinding(digest string, size int64) bool {
	return size == 0 && digest == "" || size > 0 && size <= projectenvironment.MaxBytes && hashOK(digest)
}
func (q Request) VerifyEnvironment(raw []byte) error {
	return projectenvironment.Verify(q.Files.Binding.RequestID, q.EnvironmentSHA256, q.EnvironmentSize, raw)
}
func ExecuteWithEnvironment(ctx context.Context, root *os.Root, s Scope, q Request, data, environment []byte, authorize func(context.Context) error) (Record, error) {
	if e := q.VerifyEnvironment(environment); e != nil {
		return Record{}, e
	}
	owned := append([]byte(nil), environment...)
	defer clear(owned)
	return execute(ctx, root, s, q, data, authorize, nativeDriver{environment: owned})
}
func execute(ctx context.Context, root *os.Root, s Scope, q Request, data []byte, authorize func(context.Context) error, d driver) (out Record, err error) {
	digest, err := q.Digest(s)
	if err != nil || authorize == nil {
		return out, errors.Join(ErrInvalid, err)
	}
	raw, _ := json.Marshal(q)
	if err = json.Unmarshal(raw, &q); err != nil {
		return out, err
	}
	life, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	guard := func() error {
		if e := life.Err(); e != nil {
			return e
		}
		now := time.Now().UTC()
		if now.Before(q.Files.IssuedAt) || !now.Before(q.Files.Deadline) {
			return projectrunner.ErrExpired
		}
		return authorize(life)
	}
	if err = guard(); err != nil {
		return out, err
	}
	dir, err := lock(life, root)
	if err != nil {
		return out, err
	}
	defer dir.Close()
	j, err := read(root, s)
	if err != nil {
		return out, err
	}
	for _, r := range j.Records {
		if r.Request.Files.Binding.RequestID == q.Files.Binding.RequestID {
			if r.RequestSHA256 != digest {
				return out, ErrConflict
			}
			if r.State == projectrunner.Running || r.State == projectrunner.Unknown {
				return r, ErrUnknown
			}
			return r, nil
		}
	}
	if j.operationBlocked() {
		return out, ErrUnknown
	}
	if len(j.Records) > 0 {
		last := j.Records[len(j.Records)-1]
		if last.State == projectrunner.Running || last.State == projectrunner.Unknown {
			return out, ErrUnknown
		}
		out.Current = last.Current
		out.Installed = last.Installed
	}
	if q.Files.ExpectedRevision != j.Revision || q.Files.Binding.LeaseEpoch <= j.Epoch || len(j.Records) >= maxRecords {
		return out, ErrConflict
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != q.Files.ArtifactSize || hex.EncodeToString(sum[:]) != q.Files.ArtifactSHA256 {
		return out, ErrInvalid
	}
	if out.Installed != nil {
		if err = d.Verify(life, s, *out.Installed); err != nil {
			return out, err
		}
	}
	previous := out.Current
	out.Request = q
	out.RequestSHA256 = digest
	out.State = projectrunner.Running
	out.Revision = j.Revision + 1
	out.StartedAt = time.Now().UTC()
	out.Steps = []Step{}
	j.Revision++
	j.Epoch = q.Files.Binding.LeaseEpoch
	j.Records = append(j.Records, out)
	encoded, _ := json.Marshal(j)
	if len(encoded) > maxJournalBytes-(256<<10) {
		return out, ErrConflict
	}
	persist := func() error { j.Records[len(j.Records)-1] = out; return save(root, dir, j, false) }
	if err = persist(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	terminalCommitted := false
	defer func() {
		if err != nil && !terminalCommitted {
			out.State = projectrunner.Unknown
			out.Retention = ""
			out.Reason = "operation_unconfirmed"
			out.FinishedAt = nil
			err = errors.Join(ErrUnknown, err, persist())
		}
	}()
	step := func(name string, fn func() error) error {
		if e := guard(); e != nil {
			return e
		}
		out.Steps = append(out.Steps, Step{Name: name, State: "running", StartedAt: time.Now().UTC()})
		if e := persist(); e != nil {
			return e
		}
		if e := fn(); e != nil {
			return e
		}
		finished := time.Now().UTC()
		out.Steps[len(out.Steps)-1].FinishedAt = &finished
		out.Steps[len(out.Steps)-1].State = "succeeded"
		return persist()
	}
	if err = step("publish_candidate", func() error {
		v, e := d.Prepare(life, root, s, q, data)
		if e == nil {
			out.Desired = &v
		}
		return e
	}); err != nil {
		return out, err
	}
	if q.EnvironmentOnly {
		if err = step("verify_runtime_package", func() error { return d.Verify(life, s, *out.Desired) }); err != nil {
			return out, err
		}
		if err = guard(); err != nil {
			return out, err
		}
		finished := time.Now().UTC()
		out.FinishedAt = &finished
		out.State = projectrunner.Succeeded
		if err = persist(); err != nil {
			return out, err
		}
		terminalCommitted = true
		return out, nil
	}
	if out.Installed != nil {
		if err = step("stop_previous", func() error { _, e := d.Stop(life, out.Installed.Definition); return e }); err != nil {
			return out, err
		}
	}
	if err = step("install_candidate", func() error {
		var receipt projectsystemd.Receipt
		var e error
		if out.Installed == nil {
			receipt, e = d.Install(life, out.Desired.Spec)
		} else {
			receipt, e = d.Replace(life, out.Installed.Definition, out.Desired.Spec)
		}
		if e == nil && receipt != out.Desired.Definition {
			e = ErrConflict
		}
		if e == nil {
			out.Installed = out.Desired
		}
		return e
	}); err != nil {
		return out, err
	}
	if err = step("start_candidate", func() error { _, e := d.Start(life, out.Desired.Definition); return e }); err != nil {
		return out, err
	}
	// A health failure has a known effect: the newly installed service is ours.
	// Roll back only while the original lease is still valid; lost permissions
	// or an uncertain stop/start leave the journal blocked for reconciliation.
	healthErr := step("check_candidate", func() error { return d.Health(life, *out.Desired) })
	if healthErr != nil {
		if !errors.Is(healthErr, projectprocess.ErrHealth) {
			err = healthErr
			return out, err
		}
		if err = guard(); err != nil {
			return out, err
		}
		// The health probe has ended; mark it finished before recording rollback.
		finished := time.Now().UTC()
		out.Steps[len(out.Steps)-1].FinishedAt = &finished
		out.Steps[len(out.Steps)-1].State = "failed"
		if err = persist(); err != nil {
			return out, err
		}
		if err = step("stop_failed_candidate", func() error { _, e := d.Stop(life, out.Desired.Definition); return e }); err != nil {
			return out, err
		}
		if previous != nil {
			if err = step("restore_previous_definition", func() error {
				if e := d.Verify(life, s, *previous); e != nil {
					return e
				}
				receipt, e := d.Replace(life, out.Desired.Definition, previous.Spec)
				if e == nil && receipt != previous.Definition {
					e = ErrConflict
				}
				if e == nil {
					out.Installed = previous
				}
				return e
			}); err != nil {
				return out, err
			}
			if err = step("start_previous", func() error { _, e := d.Start(life, previous.Definition); return e }); err != nil {
				return out, err
			}
			if err = step("check_previous", func() error { return d.Health(life, *previous) }); err != nil {
				return out, err
			}
			if err = step("restore_startup_policy", func() error { _, e := d.Enable(life, previous.Definition, previous.Enabled); return e }); err != nil {
				return out, err
			}
			out.Reason = "health_failed_rolled_back"
		} else {
			if err = step("disable_failed_candidate", func() error { _, e := d.Enable(life, out.Desired.Definition, false); return e }); err != nil {
				return out, err
			}
			out.Reason = "health_failed_stopped"
			installed := *out.Installed
			installed.Enabled = false
			out.Installed = &installed
		}
		out.Current = previous
		out.State = projectrunner.Failed
	} else {
		if err = step("set_startup_policy", func() error { _, e := d.Enable(life, out.Desired.Definition, out.Desired.Enabled); return e }); err != nil {
			return out, err
		}
		out.Current = out.Desired
		out.State = projectrunner.Succeeded
	}
	if err = guard(); err != nil {
		return out, err
	}
	finished := time.Now().UTC()
	out.FinishedAt = &finished
	if out.State == projectrunner.Succeeded && q.RetainVersions > 0 {
		out.Retention = "pending"
	}
	if err = persist(); err != nil {
		return out, err
	}
	terminalCommitted = true
	if out.Retention == "pending" {
		out.Retention = "complete"
		if cleanupErr := pruneVersions(life, root, dir, &j, q.RetainVersions, guard); cleanupErr != nil {
			out.Retention = "deferred"
		}
		if err = persist(); err != nil {
			return out, errors.Join(ErrUnknown, err)
		}
	}
	return out, nil
}
