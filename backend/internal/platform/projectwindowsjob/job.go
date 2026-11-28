// Package projectwindowsjob switches already prepared Windows wrapper releases.
// The caller supplies current authorization; preparing artifacts and exposing a
// remote API are separate operations. No arbitrary scripts or PIDs are accepted.
package projectwindowsjob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	"reflect"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid Windows service deployment")
var ErrConflict = errors.New("Windows service deployment binding changed")
var ErrUnknown = errors.New("Windows service deployment outcome requires reconciliation")
var ErrUnsupported = errors.New("Windows service deployment requires Windows LocalSystem")

const maxRecords = 128
const maxJournalBytes = 8 << 20

type Scope struct {
	Owner             projectfilejob.Owner          `json:"owner"`
	Binding           projectpublish.WindowsBinding `json:"binding"`
	Name              string                        `json:"name"`
	PublicationRoot   string                        `json:"publicationRoot"`
	WrapperExecutable string                        `json:"wrapperExecutable"`
	WrapperSHA256     string                        `json:"wrapperSha256"`
	Account           string                        `json:"account"`
	// An entry explicitly pinned by the local operator selects native SCM hosting.
	NativeExecutable       string `json:"nativeExecutable,omitempty"`
	NativeWorkingDirectory string `json:"nativeWorkingDirectory,omitempty"`
	// A local consumer binds a preparation-only runtime unit to one service SID.
	RuntimeConsumerUnit string `json:"runtimeConsumerUnit,omitempty"`
	RuntimeConsumerName string `json:"runtimeConsumerName,omitempty"`
}
type Version struct {
	RetainVersions int                           `json:"retainVersions,omitempty"`
	Spec           projectscm.Spec               `json:"spec"`
	Publication    projectpublish.WindowsReceipt `json:"publication"`
	ConfigSHA256   string                        `json:"configSha256"`
	Health         projectprocess.Health         `json:"health"`
}
type Request struct {
	Files   projectrunner.FileRequest `json:"files"`
	Desired Version                   `json:"desired"`
}
type Step struct {
	Name  string `json:"name"`
	State string `json:"state"`
}
type Record struct {
	Output            *ServiceOutput      `json:"-"`
	Operation         *OperationResult    `json:"-"`
	Runtime           *RuntimeObservation `json:"-"`
	Retention         string              `json:"retention,omitempty"`
	PreparationSHA256 string              `json:"preparationSha256,omitempty"`
	Request           Request             `json:"request"`
	RequestSHA256     string              `json:"requestSha256"`
	State             projectrunner.State `json:"state"`
	Steps             []Step              `json:"steps"`
	Installed         *Version            `json:"installed,omitempty"`
	Current           *Version            `json:"current,omitempty"`
	StartedAt         time.Time           `json:"startedAt"`
	FinishedAt        *time.Time          `json:"finishedAt,omitempty"`
	Reason            string              `json:"reason"`
	Resolution        *Resolution         `json:"resolution,omitempty"`
}
type View struct {
	Operations   []OperationResult `json:"operations,omitempty"`
	PendingPrune string            `json:"pendingPrune,omitempty"`
	Pruned       []string          `json:"pruned,omitempty"`
	Scope        Scope             `json:"scope"`
	Epoch        int64             `json:"epoch"`
	Records      []Record          `json:"records"`
}

func digest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func hashOK(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && strings.ToLower(s) == s
}
func (s Scope) Validate() error {
	if s.EnvironmentOnly() {
		if s.NativeExecutable == "" || s.RuntimeConsumerUnit == s.Owner.UnitID || !s.readerIdentity().Valid() {
			return ErrInvalid
		}
	} else if s.RuntimeConsumerName != "" {
		return ErrInvalid
	}
	for _, value := range []string{s.Owner.ProjectID, s.Owner.UnitID, s.Owner.TargetID, s.Owner.RunnerID} {
		id, e := uuid.Parse(value)
		if e != nil || id == uuid.Nil || id.String() != value {
			return ErrInvalid
		}
	}
	if s.Binding.Validate() != nil || s.Binding.Owner.ProjectID != s.Owner.ProjectID || s.Binding.Owner.UnitID != s.Owner.UnitID || !strings.HasPrefix(s.Binding.ReaderSID, "S-1-5-80-") {
		return ErrInvalid
	}
	root := s.PublicationRoot
	if len(root) < 4 || len(root) > 160 || root[0] < 'A' || root[0] > 'Z' || root[1:3] != `:\` || !artifactzip.PortableName(strings.ReplaceAll(root[3:], `\`, "/")) {
		return ErrInvalid
	}
	executable := s.WrapperExecutable
	if s.NativeExecutable != "" {
		if s.WrapperSHA256 != "" || s.WrapperExecutable != "" || !artifactzip.PortableName(s.NativeExecutable) || !strings.HasSuffix(strings.ToLower(s.NativeExecutable), ".exe") || len(s.NativeWorkingDirectory) < 4 || s.NativeWorkingDirectory[1:3] != `:\` || !artifactzip.PortableName(strings.ReplaceAll(s.NativeWorkingDirectory[3:], `\`, "/")) {
			return ErrInvalid
		}
		executable = root + `\` + strings.ReplaceAll(s.NativeExecutable, "/", `\`)
	} else if s.NativeWorkingDirectory != "" || !hashOK(s.WrapperSHA256) || s.WrapperExecutable != root+`\`+s.Binding.Directory()+`\nt-app-runner.exe` {
		return ErrInvalid
	}
	_, e := projectscm.Render(projectscm.Spec{Identity: s.identity(), DisplayName: "Next Terminal " + s.Name, Executable: executable, Arguments: []string{}, Account: s.Account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10})
	return e
}
func (s Scope) identity() projectscm.Identity {
	return projectscm.Identity{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID, Name: s.Name}
}
func (s Scope) EnvironmentOnly() bool { return s.RuntimeConsumerUnit != "" }
func (s Scope) readerIdentity() projectscm.Identity {
	if s.EnvironmentOnly() {
		return projectscm.Identity{ProjectID: s.Owner.ProjectID, UnitID: s.RuntimeConsumerUnit, Name: s.RuntimeConsumerName}
	}
	return s.identity()
}
func (s Scope) validHealth(h projectprocess.Health) bool {
	if s.EnvironmentOnly() {
		return h == (projectprocess.Health{Kind: "none"})
	}
	return h.Validate() == nil
}
func (s Scope) configPath(v Version) string {
	return s.PublicationRoot + `\` + s.Binding.Directory() + `\wrapper-` + v.Publication.Source.AttemptID + ".json"
}
func (v Version) validate(s Scope) error {
	if v.RetainVersions < 0 || v.RetainVersions > 20 {
		return ErrInvalid
	}
	if s.Validate() != nil || v.Publication.Binding != s.Binding || !hashOK(v.ConfigSHA256) || !hashOK(v.Publication.ManifestSHA256) || !s.validHealth(v.Health) {
		return ErrInvalid
	}
	source := v.Publication.Source
	id, e := uuid.Parse(source.AttemptID)
	if e != nil || id == uuid.Nil || id.String() != source.AttemptID || !hashOK(source.ArtifactSHA256) || !hashOK(source.ManifestSHA256) || source.FileCount < 1 || source.EntryCount < source.FileCount || source.EntryCount > artifactzip.MaxEntries || source.ExpandedSize < 0 || source.ExpandedSize > artifactzip.MaxExpandedBytes {
		return ErrInvalid
	}
	want := projectscm.Spec{Identity: s.identity(), DisplayName: "Next Terminal " + s.Name, Executable: s.WrapperExecutable, Arguments: []string{"--service", s.identity().ServiceName(), "--config", s.configPath(v), "--config-sha256", v.ConfigSHA256}, Account: s.Account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}
	if s.NativeExecutable != "" {
		want = nativeSpec(s, v.Publication, v.Spec.Arguments)
		def, e := projectscm.Render(want)
		if e != nil || v.ConfigSHA256 != def.Receipt.SHA256 {
			return ErrInvalid
		}
	}
	if !reflect.DeepEqual(want, v.Spec) {
		return ErrConflict
	}
	_, e = projectscm.Render(v.Spec)
	return e
}
func serviceFiles(f projectrunner.FileRequest) bool {
	return f.IIS == nil && f.Compose == nil && f.RetainVersions == 0
}
func (q Request) Validate(s Scope) error {
	if !serviceFiles(q.Files) {
		return ErrInvalid
	}
	f := q.Files
	if f.Validate() != nil || f.Platform.OS != "windows" || f.Binding.ProjectID != s.Owner.ProjectID || f.UnitID != s.Owner.UnitID || f.Binding.TargetID != s.Owner.TargetID || f.Binding.RunnerID != s.Owner.RunnerID || f.ArtifactSHA256 != q.Desired.Publication.Source.ArtifactSHA256 {
		return ErrInvalid
	}
	return q.Desired.validate(s)
}

func nativeSpec(s Scope, p projectpublish.WindowsReceipt, args []string) projectscm.Spec {
	return projectscm.Spec{Identity: s.identity(), DisplayName: "Next Terminal " + s.Name, Executable: s.PublicationRoot + `\` + s.Binding.Directory() + `\` + p.Payload() + `\` + strings.ReplaceAll(s.NativeExecutable, "/", `\`), Arguments: append([]string{}, args...), Account: s.Account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}
}
func (j View) validate(s Scope) error {
	if s.EnvironmentOnly() && (len(j.Records) != 0 || j.Epoch != 0) {
		return ErrInvalid
	}
	if j.Scope != s || s.Validate() != nil || j.Records == nil || len(j.Records) > maxRecords {
		return ErrInvalid
	}
	epoch := int64(0)
	seen := map[string]bool{}
	for i, r := range j.Records {
		if r.PreparationSHA256 != "" && !hashOK(r.PreparationSHA256) {
			return ErrInvalid
		}
		q := r.Request
		if r.Retention != "" && (r.Retention != "complete" || r.State != projectrunner.Succeeded || q.Desired.RetainVersions == 0) {
			return ErrInvalid
		}
		id := q.Files.Binding.RequestID
		if q.Validate(s) != nil || r.RequestSHA256 != digest(q) || q.Files.ExpectedRevision != int64(i) || q.Files.Binding.LeaseEpoch <= epoch || seen[id] || r.StartedAt.Before(q.Files.IssuedAt) || !r.StartedAt.Before(q.Files.Deadline) || len(r.Steps) > 10 {
			return ErrInvalid
		}
		seen[id] = true
		epoch = q.Files.Binding.LeaseEpoch
		for _, v := range []*Version{r.Installed, r.Current} {
			if v != nil && v.validate(s) != nil {
				return ErrInvalid
			}
		}
		switch r.State {
		case projectrunner.Running, projectrunner.Unknown:
			if i != len(j.Records)-1 || r.FinishedAt != nil {
				return ErrInvalid
			}
		case projectrunner.Succeeded, projectrunner.Failed:
			if r.FinishedAt == nil || r.FinishedAt.Before(r.StartedAt) || r.Resolution == nil && !r.FinishedAt.Before(q.Files.Deadline) {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		if r.State == projectrunner.Succeeded && (!reflect.DeepEqual(r.Current, &q.Desired) || !reflect.DeepEqual(r.Installed, &q.Desired)) {
			return ErrInvalid
		}
		var previousInstalled, previousCurrent *Version
		if i > 0 {
			previousInstalled = j.Records[i-1].Installed
			previousCurrent = j.Records[i-1].Current
		}
		if r.Resolution != nil {
			if e := r.validateResolution(previousInstalled, previousCurrent); e != nil {
				return e
			}
		}
		sequence := []string{}
		if previousInstalled != nil {
			sequence = append(sequence, "stop_previous")
		}
		sequence = append(sequence, "install_candidate", "verify_identity", "start_candidate", "health_candidate")
		healthIndex := len(sequence) - 1
		rolledBack := len(r.Steps) > healthIndex && r.Steps[healthIndex].State == "failed"
		if rolledBack {
			sequence = append(sequence, "stop_candidate")
			if previousCurrent != nil {
				sequence = append(sequence, "restore_previous", "start_previous", "health_previous")
			}
		}
		if len(r.Steps) > len(sequence) {
			return ErrInvalid
		}
		for k, step := range r.Steps {
			if step.Name != sequence[k] || step.State == "failed" && step.Name != "health_candidate" && step.Name != "health_previous" {
				return ErrInvalid
			}
			if step.State != "succeeded" && step.State != "failed" && step.State != "running" || step.State == "running" && (k != len(r.Steps)-1 || r.FinishedAt != nil && r.Resolution == nil) {
				return ErrInvalid
			}
		}
		if (r.State == projectrunner.Succeeded || r.State == projectrunner.Failed) && r.Resolution == nil {
			if len(r.Steps) != len(sequence) || r.Steps[len(r.Steps)-1].State != "succeeded" {
				return ErrInvalid
			}
			if r.State == projectrunner.Succeeded {
				if rolledBack || r.Reason != "healthy" {
					return ErrInvalid
				}
			} else {
				wantInstalled := previousCurrent
				wantReason := "health_failed_restored"
				if previousCurrent == nil {
					wantInstalled = &q.Desired
					wantReason = "health_failed_stopped"
				}
				if !rolledBack || r.Reason != wantReason || !reflect.DeepEqual(r.Current, previousCurrent) || !reflect.DeepEqual(r.Installed, wantInstalled) {
					return ErrInvalid
				}
			}
		}
	}
	for _, id := range append(append([]string{}, j.Pruned...), j.PendingPrune) {
		if id == "" {
			continue
		}
		if !seen[id] {
			return ErrInvalid
		}
		delete(seen, id)
		if last := j.Records[len(j.Records)-1]; last.Current != nil && versionID(*last.Current) == id || last.Installed != nil && versionID(*last.Installed) == id {
			return ErrConflict
		}
	}
	if err := j.validateOperations(); err != nil {
		return err
	}
	if epoch != j.Epoch {
		return ErrInvalid
	}
	return nil
}

type storage interface {
	load() (View, error)
	save(View) error
}
type driver interface {
	Verify(context.Context, Version) error
	Inspect(context.Context, Version) error
	Install(context.Context, *Version, Version) error
	Identity(context.Context, Version) error
	Start(context.Context, Version) error
	Stop(context.Context, Version) error
	Health(context.Context, Version) error
}

func apply(ctx context.Context, s Scope, q Request, store storage, d driver, authorize func(context.Context) error, preparation ...string) (out Record, err error) {
	if s.EnvironmentOnly() {
		return out, ErrInvalid
	}
	if len(preparation) > 1 || len(preparation) == 1 && !hashOK(preparation[0]) {
		return out, ErrInvalid
	}
	preparationHash := ""
	if len(preparation) == 1 {
		preparationHash = preparation[0]
	}
	if q.Validate(s) != nil || authorize == nil {
		return out, ErrInvalid
	}
	raw, _ := json.Marshal(q)
	if e := json.Unmarshal(raw, &q); e != nil {
		return out, e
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
		if e := authorize(life); e != nil {
			return e
		}
		return life.Err()
	}
	if err = guard(); err != nil {
		return out, err
	}
	j, err := store.load()
	if err != nil {
		return out, err
	}
	if err = j.validate(s); err != nil {
		return out, err
	}
	for _, old := range j.Records {
		if old.Request.Files.Binding.RequestID == q.Files.Binding.RequestID {
			if preparationHash != "" && old.PreparationSHA256 != preparationHash {
				return out, ErrConflict
			}
			if old.RequestSHA256 != digest(q) {
				return out, ErrConflict
			}
			if old.State == projectrunner.Running || old.State == projectrunner.Unknown {
				return old, ErrUnknown
			}
			return old, nil
		}
	}
	if !j.operationAllowsLease(q.Files.Binding.LeaseEpoch) || len(j.Records) >= maxRecords || q.Files.ExpectedRevision != int64(len(j.Records)) || q.Files.Binding.LeaseEpoch <= j.Epoch {
		return out, ErrConflict
	}
	if len(j.Records) > 0 {
		last := j.Records[len(j.Records)-1]
		if last.State == projectrunner.Running || last.State == projectrunner.Unknown {
			return out, ErrUnknown
		}
		out.Current = last.Current
		out.Installed = last.Installed
	}
	if err = d.Verify(life, q.Desired); err != nil {
		return out, err
	}
	if out.Installed != nil {
		if err = d.Verify(life, *out.Installed); err != nil {
			return out, err
		}
		if err = d.Inspect(life, *out.Installed); err != nil {
			return out, err
		}
	}
	if err = guard(); err != nil {
		return out, err
	}
	previous := out.Current
	out.Request = q
	out.PreparationSHA256 = preparationHash
	out.RequestSHA256 = digest(q)
	out.State = projectrunner.Running
	out.Steps = []Step{}
	out.StartedAt = time.Now().UTC()
	j.Epoch = q.Files.Binding.LeaseEpoch
	j.Records = append(j.Records, out)
	save := func() error {
		j.Records[len(j.Records)-1] = out
		if e := j.validate(s); e != nil {
			return e
		}
		return store.save(j)
	}
	if err = save(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	complete := false
	defer func() {
		if err != nil && !complete {
			out.State = projectrunner.Unknown
			out.Reason = "operation_unconfirmed"
			out.FinishedAt = nil
			err = errors.Join(ErrUnknown, err, save())
		}
	}()
	step := func(name string, fn func() error) error {
		if e := guard(); e != nil {
			return e
		}
		out.Steps = append(out.Steps, Step{name, "running"})
		if e := save(); e != nil {
			return e
		}
		// Persisting intent may block on storage. Recheck the lease and current
		// authorization after that wait, immediately before the native effect.
		if e := guard(); e != nil {
			return e
		}
		e := fn()
		if e != nil {
			if errors.Is(e, projectprocess.ErrHealth) {
				out.Steps[len(out.Steps)-1].State = "failed"
				if saveErr := save(); saveErr != nil {
					return saveErr
				}
			}
			return e
		}
		if e = guard(); e != nil {
			return e
		}
		out.Steps[len(out.Steps)-1].State = "succeeded"
		return save()
	}
	if out.Installed != nil {
		if err = step("stop_previous", func() error { return d.Stop(life, *out.Installed) }); err != nil {
			return out, err
		}
	}
	if err = step("install_candidate", func() error {
		if e := d.Install(life, out.Installed, q.Desired); e != nil {
			return e
		}
		out.Installed = &q.Desired
		return nil
	}); err != nil {
		return out, err
	}
	if err = step("verify_identity", func() error { return d.Identity(life, q.Desired) }); err != nil {
		return out, err
	}
	if err = step("start_candidate", func() error { return d.Start(life, q.Desired) }); err != nil {
		return out, err
	}
	err = step("health_candidate", func() error { return d.Health(life, q.Desired) })
	if err != nil && !errors.Is(err, projectprocess.ErrHealth) {
		return out, err
	}
	if err == nil {
		out.Current = &q.Desired
		out.State = projectrunner.Succeeded
		out.Reason = "healthy"
	} else {
		if err = step("stop_candidate", func() error { return d.Stop(life, q.Desired) }); err != nil {
			return out, err
		}
		if previous != nil {
			if err = step("restore_previous", func() error {
				if e := d.Install(life, out.Installed, *previous); e != nil {
					return e
				}
				out.Installed = previous
				return nil
			}); err != nil {
				return out, err
			}
			if err = step("start_previous", func() error { return d.Start(life, *previous) }); err != nil {
				return out, err
			}
			if err = step("health_previous", func() error { return d.Health(life, *previous) }); err != nil {
				return out, err
			}
		}
		out.Current = previous
		out.State = projectrunner.Failed
		out.Reason = "health_failed_restored"
		if previous == nil {
			out.Reason = "health_failed_stopped"
		}
	}
	if err = guard(); err != nil {
		return out, err
	}
	now := time.Now().UTC()
	out.FinishedAt = &now
	if err = save(); err != nil {
		return out, err
	}
	complete = true
	return out, nil
}
