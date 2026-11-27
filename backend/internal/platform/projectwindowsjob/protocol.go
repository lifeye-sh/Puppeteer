package projectwindowsjob

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwrapper"
	"time"
	"unicode/utf8"
)

// PreparationStream stages an approved package/configuration only. It does not
// grant permission to install, start or stop a Windows service.
const PreparationStream = "project-windows.prepare.v1"
const RetentionCapability = "project-windows.retention.v1"
const MaxProgramBytes = 512 << 10

func (s Scope) Digest() (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	return digest(s), nil
}

// Program (including environment values) travels as a separate, bounded body
// after the artifact. The control frame and receipt contain only its digest.
type PreparationMessage struct {
	RetainVersions  int                       `json:"retainVersions,omitempty"`
	Type            string                    `json:"type"`
	ConnectionEpoch int64                     `json:"connectionEpoch"`
	ScopeSHA256     string                    `json:"scopeSha256"`
	RequestSHA256   string                    `json:"requestSha256"`
	Files           projectrunner.FileRequest `json:"files"`
	Health          projectprocess.Health     `json:"health"`
	ProgramSHA256   string                    `json:"programSha256"`
	ProgramSize     int64                     `json:"programSize"`
}

func NewPreparationMessage(s Scope, q PrepareRequest, epoch int64) (PreparationMessage, []byte, error) {
	if q.Validate(s) != nil || epoch < 1 {
		return PreparationMessage{}, nil, ErrInvalid
	}
	raw, err := json.Marshal(q.Program)
	if err != nil {
		return PreparationMessage{}, nil, ErrInvalid
	}
	hash := sha256.Sum256(raw)
	scope, _ := s.Digest()
	m := PreparationMessage{RetainVersions: q.RetainVersions, Type: PreparationStream, ConnectionEpoch: epoch, ScopeSHA256: scope, RequestSHA256: digest(q), Files: q.Files, Health: q.Health, ProgramSHA256: hex.EncodeToString(hash[:]), ProgramSize: int64(len(raw))}
	return m, raw, m.Validate()
}
func (m PreparationMessage) Validate() error {
	if m.RetainVersions < 0 || m.RetainVersions > 20 || !serviceFiles(m.Files) {
		return ErrInvalid
	}
	if m.Type != PreparationStream || m.ConnectionEpoch < 1 || !hashOK(m.ScopeSHA256) || !hashOK(m.RequestSHA256) || !hashOK(m.ProgramSHA256) || m.Files.Validate() != nil || m.Files.Platform.OS != "windows" || m.Health.Validate() != nil && m.Health != (projectprocess.Health{Kind: "none"}) || m.ProgramSize < 1 || m.ProgramSize > MaxProgramBytes {
		return ErrInvalid
	}
	return nil
}
func DecodePreparationMessage(raw []byte) (PreparationMessage, error) {
	var m PreparationMessage
	if err := projectrunner.DecodeBounded(raw, &m); err != nil {
		return m, err
	}
	return m, m.Validate()
}
func (m PreparationMessage) Request(s Scope, raw []byte) (PrepareRequest, error) {
	var p projectwrapper.Program
	scope, err := s.Digest()
	if err != nil || m.Validate() != nil || scope != m.ScopeSHA256 || int64(len(raw)) != m.ProgramSize || !utf8.Valid(raw) {
		return PrepareRequest{}, ErrInvalid
	}
	hash := sha256.Sum256(raw)
	if hex.EncodeToString(hash[:]) != m.ProgramSHA256 || json.Unmarshal(raw, &p) != nil {
		return PrepareRequest{}, ErrInvalid
	}
	// Exact canonical representation rejects duplicate, unknown and case-aliased
	// keys without relaxing the normal 16 KiB control-frame limit.
	canonical, err := json.Marshal(p)
	defer clear(canonical)
	if err != nil || !bytes.Equal(raw, canonical) {
		return PrepareRequest{}, ErrInvalid
	}
	q := PrepareRequest{RetainVersions: m.RetainVersions, Files: m.Files, Program: p, Health: m.Health}
	if q.Validate(s) != nil || digest(q) != m.RequestSHA256 {
		return PrepareRequest{}, ErrInvalid
	}
	return q, nil
}

type PreparedReceipt struct {
	Binding        projectrunner.Binding `json:"binding"`
	ScopeSHA256    string                `json:"scopeSha256"`
	RequestSHA256  string                `json:"requestSha256"`
	State          string                `json:"state"`
	ConfigSHA256   string                `json:"configSha256"`
	ManifestSHA256 string                `json:"manifestSha256"`
	StartedAt      time.Time             `json:"startedAt"`
	FinishedAt     time.Time             `json:"finishedAt"`
}

func NewPreparedReceipt(s Scope, q PrepareRequest, prepared Request, status PreparationStatus) (PreparedReceipt, error) {
	if q.Validate(s) != nil || prepared.Validate(s) != nil || prepared.Files != q.Files || prepared.Desired.Health != q.Health || status.RequestID != q.Files.Binding.RequestID || status.RequestSHA256 != digest(q) || status.State != "ready" || status.Phase != "complete" || status.FinishedAt == nil || status.AbandonedAt != nil {
		return PreparedReceipt{}, ErrInvalid
	}
	scope, _ := s.Digest()
	r := PreparedReceipt{q.Files.Binding, scope, digest(q), "ready", prepared.Desired.ConfigSHA256, prepared.Desired.Publication.ManifestSHA256, status.StartedAt, *status.FinishedAt}
	return r, r.Validate(s, q)
}
func (r PreparedReceipt) Validate(s Scope, q PrepareRequest) error {
	scope, err := s.Digest()
	if err != nil || q.Validate(s) != nil || r.Binding != q.Files.Binding || r.ScopeSHA256 != scope || r.RequestSHA256 != digest(q) || r.State != "ready" || !hashOK(r.ConfigSHA256) || !hashOK(r.ManifestSHA256) || r.StartedAt.Before(q.Files.IssuedAt) || !r.StartedAt.Before(q.Files.Deadline) || r.FinishedAt.Before(r.StartedAt) || !r.FinishedAt.Before(q.Files.Deadline) {
		return ErrInvalid
	}
	return nil
}
func DecodePreparedReceipt(raw []byte, s Scope, q PrepareRequest) (PreparedReceipt, error) {
	var r PreparedReceipt
	if err := projectrunner.DecodeBounded(raw, &r); err != nil {
		return r, err
	}
	return r, r.Validate(s, q)
}
