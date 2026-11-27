package projectservicejob

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"time"
)

const Stream = "project-systemd.v1"
const EnvironmentCapability = "project-systemd.environment.v1"
const RetentionCapability = "project-systemd.retention.v1"

func (s Scope) Validate() error {
	if !s.valid() {
		return ErrScope
	}
	_, err := projectsystemd.Render(projectsystemd.Spec{Identity: s.identity(), Executable: "/usr/bin/true", WorkingDirectory: s.PublicationParent, User: s.User, Group: s.Group, Restart: "no", StartTimeoutSeconds: 1, StopTimeoutSeconds: 1, MemoryMaxBytes: 16 << 20, TasksMax: 1, CPUQuotaPercent: 1})
	return err
}
func (s Scope) Digest() (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

type Message struct {
	Type            string  `json:"type"`
	ConnectionEpoch int64   `json:"connectionEpoch"`
	ScopeSHA256     string  `json:"scopeSha256"`
	Request         Request `json:"request"`
}

func DecodeMessage(raw []byte) (Message, error) {
	var m Message
	if err := projectrunner.DecodeBounded(raw, &m); err != nil {
		return m, err
	}
	if m.Type != Stream || m.ConnectionEpoch < 1 || m.Request.Files.Validate() != nil || len(m.ScopeSHA256) != 64 {
		return m, ErrInvalid
	}
	return m, nil
}

type Receipt struct {
	Retention             string                `json:"retention,omitempty"`
	Binding               projectrunner.Binding `json:"binding"`
	RequestSHA256         string                `json:"requestSha256"`
	ScopeSHA256           string                `json:"scopeSha256"`
	State                 projectrunner.State   `json:"state"`
	Revision              int64                 `json:"revision"`
	ArtifactSHA256        string                `json:"artifactSha256"`
	ManifestSHA256        string                `json:"manifestSha256"`
	CurrentArtifactSHA256 string                `json:"currentArtifactSha256"`
	DefinitionSHA256      string                `json:"definitionSha256"`
	Reason                string                `json:"reason"`
	Steps                 []Step                `json:"steps"`
	StartedAt             time.Time             `json:"startedAt"`
	FinishedAt            time.Time             `json:"finishedAt"`
}

func (r Record) Receipt(s Scope) (Receipt, error) {
	var out Receipt
	if r.FinishedAt == nil || r.Desired == nil || !s.EnvironmentOnly && r.Installed == nil {
		return out, ErrUnknown
	}
	scope, err := s.Digest()
	if err != nil {
		return out, err
	}
	out = Receipt{Binding: r.Request.Files.Binding, RequestSHA256: r.RequestSHA256, ScopeSHA256: scope, State: r.State, Revision: r.Revision, ArtifactSHA256: r.Request.Files.ArtifactSHA256, ManifestSHA256: r.Desired.Publication.Source.ManifestSHA256, Reason: r.Reason, Steps: r.Steps, StartedAt: r.StartedAt, FinishedAt: *r.FinishedAt}
	if r.Installed != nil {
		out.DefinitionSHA256 = r.Installed.Definition.SHA256
	}
	if s.EnvironmentOnly {
		out.CurrentArtifactSHA256 = out.ArtifactSHA256
	}
	if r.Current != nil {
		out.CurrentArtifactSHA256 = r.Current.Publication.Source.ArtifactSHA256
	}
	out.Retention = r.Retention
	return out, out.Validate(s, r.Request)
}
func hashOK(s string) bool {
	raw, e := hex.DecodeString(s)
	return e == nil && len(raw) == 32 && hex.EncodeToString(raw) == s
}
func (r Receipt) Validate(s Scope, q Request) error {
	if !validRetention(r.Retention, q.RetainVersions, r.State) {
		return ErrInvalid
	}
	digest, e := q.Digest(s)
	if e != nil {
		return e
	}
	scope, e := s.Digest()
	if e != nil {
		return e
	}
	if r.Binding != q.Files.Binding || r.RequestSHA256 != digest || r.ScopeSHA256 != scope || r.Revision != q.Files.ExpectedRevision+1 || r.ArtifactSHA256 != q.Files.ArtifactSHA256 || !hashOK(r.ManifestSHA256) || !s.EnvironmentOnly && !hashOK(r.DefinitionSHA256) {
		return ErrInvalid
	}
	if r.StartedAt.Before(q.Files.IssuedAt) || !r.StartedAt.Before(q.Files.Deadline) || r.FinishedAt.Before(r.StartedAt) || !r.FinishedAt.Before(q.Files.Deadline) || len(r.Steps) == 0 || len(r.Steps) > 16 {
		return ErrInvalid
	}
	previousEnd := r.StartedAt
	for _, step := range r.Steps {
		if step.Name == "" || step.FinishedAt == nil || step.StartedAt.Before(r.StartedAt) || step.FinishedAt.Before(step.StartedAt) || step.FinishedAt.After(r.FinishedAt) || step.State != "succeeded" && step.State != "failed" {
			return ErrInvalid
		}
		if step.StartedAt.Before(previousEnd) {
			return ErrInvalid
		}
		previousEnd = *step.FinishedAt
	}
	if r.State == projectrunner.Succeeded {
		if r.Reason != "" || r.CurrentArtifactSHA256 != q.Files.ArtifactSHA256 {
			return ErrInvalid
		}
	} else if r.State == projectrunner.Failed {
		if r.Reason == "health_failed_stopped" {
			if r.CurrentArtifactSHA256 != "" {
				return ErrInvalid
			}
		} else if r.Reason == "health_failed_rolled_back" {
			if !hashOK(r.CurrentArtifactSHA256) {
				return ErrInvalid
			}
		} else {
			return ErrInvalid
		}
	} else {
		return ErrInvalid
	}
	expected := []string{"publish_candidate"}
	if s.EnvironmentOnly {
		if r.State != projectrunner.Succeeded || r.DefinitionSHA256 != "" || len(r.Steps) != 2 || r.Steps[0].Name != "publish_candidate" || r.Steps[1].Name != "verify_runtime_package" || r.Steps[0].State != "succeeded" || r.Steps[1].State != "succeeded" {
			return ErrInvalid
		}
		return nil
	}
	if q.Files.ExpectedRevision > 0 {
		expected = append(expected, "stop_previous")
	}
	expected = append(expected, "install_candidate", "start_candidate", "check_candidate")
	if r.State == projectrunner.Succeeded {
		expected = append(expected, "set_startup_policy")
	} else if r.Reason == "health_failed_stopped" {
		expected = append(expected, "stop_failed_candidate", "disable_failed_candidate")
	} else {
		expected = append(expected, "stop_failed_candidate", "restore_previous_definition", "start_previous", "check_previous", "restore_startup_policy")
	}
	if len(r.Steps) != len(expected) {
		return ErrInvalid
	}
	for i, name := range expected {
		state := "succeeded"
		if name == "check_candidate" && r.State == projectrunner.Failed {
			state = "failed"
		}
		if r.Steps[i].Name != name || r.Steps[i].State != state {
			return ErrInvalid
		}
	}
	return nil
}
func DecodeReceipt(raw []byte, s Scope, q Request) (Receipt, error) {
	var r Receipt
	if e := projectrunner.DecodeBounded(raw, &r); e != nil {
		return r, e
	}
	return r, r.Validate(s, q)
}
