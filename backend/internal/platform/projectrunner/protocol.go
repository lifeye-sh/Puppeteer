// Package projectrunner defines the project deployment wire contract. It does
// not open connections, execute commands, authenticate peers, or persist locks.
package projectrunner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

const Protocol = "project-runner.v1"
const ProbeHost = "probe.host"
const MaxMessageBytes = 16 * 1024
const MaxProbeDuration = 2 * time.Minute

var (
	ErrInvalid     = errors.New("invalid project runner message")
	ErrDenied      = errors.New("project runner scope denied")
	ErrExpired     = errors.New("project runner deadline or lease expired")
	ErrUnsupported = errors.New("unsupported project runner capability")
	ErrTransition  = errors.New("invalid project runner transition")
	uuidPattern    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Binding is repeated in receipts. RequestID is the immutable attempt ID, not a
// permission to retry. A future durable runner must deduplicate it before work.
type Binding struct {
	Protocol   string `json:"protocol"`
	RequestID  string `json:"requestId"`
	ProjectID  string `json:"projectId"`
	PlanID     string `json:"planId"`
	PlanSHA256 string `json:"planSha256"`
	RunID      string `json:"runId"`
	TargetID   string `json:"targetId"`
	StepID     string `json:"stepId"`
	ActorID    string `json:"actorId"`
	RunnerID   string `json:"runnerId"`
	LeaseEpoch int64  `json:"leaseEpoch"`
}

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

// No command, environment, credential, URL or arbitrary script fields are
// accepted. Additional operations require separately reviewed typed contracts.
type Request struct {
	Binding   Binding   `json:"binding"`
	Operation string    `json:"operation"`
	Platform  Platform  `json:"platform"`
	IssuedAt  time.Time `json:"issuedAt"`
	Deadline  time.Time `json:"deadline"`
}

// Grant is supplied by trusted authorization code, never decoded from a peer.
// Its scope is exactly one request. Fresh grant resolution is required before
// dispatch; construction of this value alone is not authentication.
type Grant struct {
	Binding       Binding
	RequestSHA256 string
	Operation     string
	Platform      Platform
	ExpiresAt     time.Time
}

// Capability must come from the authenticated runner selected for the target,
// not from an untrusted client or inventory protocol label such as SSH/RDP.
type Capability struct {
	Protocol   string
	RunnerID   string
	Platform   Platform
	Operations []string
}

func validID(s string) bool {
	return uuidPattern.MatchString(s) && s != "00000000-0000-0000-0000-000000000000"
}

func (b Binding) validate() error {
	if b.Protocol != Protocol || b.LeaseEpoch <= 0 || !digestPattern.MatchString(b.PlanSHA256) {
		return ErrInvalid
	}
	for _, id := range []string{b.RequestID, b.ProjectID, b.PlanID, b.RunID, b.TargetID, b.StepID, b.ActorID, b.RunnerID} {
		if !validID(id) {
			return ErrInvalid
		}
	}
	return nil
}

func (p Platform) valid() bool {
	return (p.OS == "linux" || p.OS == "windows") && (p.Architecture == "amd64" || p.Architecture == "arm64")
}
func (p Platform) Known() bool { return p.valid() }

func validTime(t time.Time) bool {
	_, offset := t.Zone()
	return t.Year() >= 2000 && t.Year() < 10000 && offset == 0
}

func (r Request) Validate() error {
	if err := r.Binding.validate(); err != nil {
		return err
	}
	if r.Operation != ProbeHost {
		return ErrUnsupported
	}
	if !r.Platform.valid() || !validTime(r.IssuedAt) || !validTime(r.Deadline) || !r.Deadline.After(r.IssuedAt) || r.Deadline.Sub(r.IssuedAt) > MaxProbeDuration {
		return ErrInvalid
	}
	return nil
}

// Digest is canonical for this typed version, including the attempt and epoch.
// It binds a receipt to all request fields, not only the plan's configuration.
func (r Request) Digest() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	r.IssuedAt, r.Deadline = r.IssuedAt.UTC(), r.Deadline.UTC()
	raw, err := json.Marshal(r)
	if err != nil {
		return "", ErrInvalid
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}

func (r Request) Authorize(now time.Time, g Grant, c Capability) error {
	digest, err := r.Digest()
	if err != nil {
		return err
	}
	if g.RequestSHA256 != digest || g.Binding != r.Binding || g.Operation != r.Operation || g.Platform != r.Platform {
		return ErrDenied
	}
	if now.Before(r.IssuedAt) || !now.Before(r.Deadline) || !now.Before(g.ExpiresAt) || g.ExpiresAt.Before(r.Deadline) {
		return ErrExpired
	}
	if c.Protocol != Protocol || c.RunnerID != r.Binding.RunnerID || c.Platform != r.Platform || len(c.Operations) != 1 || c.Operations[0] != ProbeHost {
		return ErrUnsupported
	}
	return nil
}

// ProbeEvidence is deliberately limited to read-only discovery facts. A module
// being present does not prove write permission or deployment readiness.
type ProbeEvidence struct {
	Platform         Platform `json:"platform"`
	ServiceManager   string   `json:"serviceManager"`
	IISModulePresent *bool    `json:"iisModulePresent,omitempty"`
}

type Receipt struct {
	Binding       Binding        `json:"binding"`
	RequestSHA256 string         `json:"requestSha256"`
	State         State          `json:"state"`
	StartedAt     time.Time      `json:"startedAt"`
	FinishedAt    time.Time      `json:"finishedAt"`
	FailureCode   string         `json:"failureCode,omitempty"`
	Evidence      *ProbeEvidence `json:"evidence,omitempty"`
}

func receiptDigest(r Receipt) string {
	r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), r.FinishedAt.UTC()
	raw, _ := json.Marshal(r) // Called only after validating all typed fields.
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (r Receipt) Validate(request Request) error {
	digest, err := request.Digest()
	if err != nil {
		return err
	}
	if r.Binding != request.Binding || r.RequestSHA256 != digest {
		return ErrDenied
	}
	if !validTime(r.StartedAt) || !validTime(r.FinishedAt) || r.StartedAt.Before(request.IssuedAt) || r.FinishedAt.Before(r.StartedAt) || !r.FinishedAt.Before(request.Deadline) {
		return ErrInvalid
	}
	switch r.State {
	case Succeeded:
		if r.FailureCode != "" || r.Evidence == nil || r.Evidence.Platform != request.Platform {
			return ErrInvalid
		}
		e := r.Evidence
		if e.Platform.OS == "linux" {
			if (e.ServiceManager != "systemd" && e.ServiceManager != "unavailable") || e.IISModulePresent != nil {
				return ErrInvalid
			}
		} else if (e.ServiceManager != "scm" && e.ServiceManager != "unavailable") || e.IISModulePresent == nil {
			return ErrInvalid
		}
	case Failed:
		if r.Evidence != nil {
			return ErrInvalid
		}
		switch r.FailureCode {
		case "probe_failed", "permission_denied", "unsupported":
		default:
			return ErrInvalid
		}
	default:
		// An acknowledgement, process start or transport success is not a result.
		return ErrInvalid
	}
	return nil
}
