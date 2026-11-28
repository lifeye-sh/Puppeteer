package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const PreflightStream = "project-systemd.preflight.v1"
const StateDirectoryCapability = "project-systemd.state-directory.v1"

var preflightChecks = []string{"journal_revision", "service_account", "publication_directory", "artifact_paths", "runtime_executable", "disk_capacity", "installed_integrity", "service_ownership"}

func preflightCodes(q Request) []string {
	if q.EnvironmentOnly {
		return preflightChecks[:6]
	}
	if q.Spec.PersistentData {
		return append(append([]string{}, preflightChecks...), "state_directory")
	}
	return preflightChecks
}

type PreflightMessage struct {
	Type            string  `json:"type"`
	ConnectionEpoch int64   `json:"connectionEpoch"`
	Request         Request `json:"request"`
}

func (m PreflightMessage) Fresh(now time.Time) error {
	if m.Type != PreflightStream || m.ConnectionEpoch < 1 || m.Request.Files.Validate() != nil || now.Before(m.Request.Files.IssuedAt) || !now.Before(m.Request.Files.Deadline) || m.Request.Files.Deadline.Sub(m.Request.Files.IssuedAt) > 30*time.Second {
		return ErrInvalid
	}
	return nil
}
func DecodePreflightMessage(raw []byte) (PreflightMessage, error) {
	var m PreflightMessage
	if e := projectrunner.DecodeBounded(raw, &m); e != nil {
		return m, e
	}
	if m.Type != PreflightStream || m.ConnectionEpoch < 1 {
		return m, ErrInvalid
	}
	return m, nil
}

type PreflightCheck struct {
	Code   string `json:"code"`
	Passed bool   `json:"passed"`
}
type PreflightReceipt struct {
	Binding         projectrunner.Binding `json:"binding"`
	RequestSHA256   string                `json:"requestSha256"`
	ScopeSHA256     string                `json:"scopeSha256"`
	ConnectionEpoch int64                 `json:"connectionEpoch"`
	ObservedAt      time.Time             `json:"observedAt"`
	Checks          []PreflightCheck      `json:"checks"`
	Ready           bool                  `json:"ready"`
}

func (r PreflightReceipt) Validate(s Scope, m PreflightMessage) error {
	codes := preflightCodes(m.Request)
	digest, e := m.Request.Digest(s)
	if e != nil {
		return e
	}
	scope, _ := s.Digest()
	if r.Binding != m.Request.Files.Binding || r.RequestSHA256 != digest || r.ScopeSHA256 != scope || r.ConnectionEpoch != m.ConnectionEpoch || r.ObservedAt.Before(m.Request.Files.IssuedAt) || !r.ObservedAt.Before(m.Request.Files.Deadline) || len(r.Checks) != len(codes) {
		return ErrInvalid
	}
	ready := true
	for i, c := range r.Checks {
		if c.Code != codes[i] {
			return ErrInvalid
		}
		ready = ready && c.Passed
	}
	if r.Ready != ready {
		return ErrInvalid
	}
	return nil
}
func DecodePreflightReceipt(raw []byte, s Scope, m PreflightMessage) (PreflightReceipt, error) {
	var r PreflightReceipt
	if e := projectrunner.DecodeBounded(raw, &r); e != nil {
		return r, e
	}
	return r, r.Validate(s, m)
}
