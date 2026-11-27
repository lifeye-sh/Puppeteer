package projectrunner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectprocess"
	"time"
)

const FileProtocol = "project-files.v1"
const ApplyFiles = "files.apply"
const FileStream = "project-files.v1"
const MaxFileDuration = 30 * time.Minute

type FileUnitCapability struct {
	Operations      bool   `json:"operations,omitempty"`
	IISScopeSHA256  string `json:"iisScopeSha256,omitempty"`
	Retention       bool   `json:"retention,omitempty"`
	Compose         bool   `json:"compose,omitempty"`
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId"`
	DirectorySHA256 string `json:"directorySha256"`
}

func (c FileUnitCapability) Valid() bool {
	return (!c.Operations || c.Compose || c.IISScopeSHA256 != "") && validID(c.ProjectID) && validID(c.UnitID) && digestPattern.MatchString(c.DirectorySHA256) && (c.IISScopeSHA256 == "" || !c.Compose && digestPattern.MatchString(c.IISScopeSHA256))
}
func FileDirectoryDigest(directory string) string {
	sum := sha256.Sum256([]byte(directory))
	return hex.EncodeToString(sum[:])
}

// ComposeBinding pins the generated definition in a release archive to the
// approved plan. Docker configuration and the daemon endpoint are local only.
type ComposeBinding struct {
	DefinitionSHA256 string                `json:"definitionSha256"`
	Health           projectprocess.Health `json:"health"`
}

func (c ComposeBinding) valid() bool {
	return digestPattern.MatchString(c.DefinitionSHA256) && (c.Health == (projectprocess.Health{Kind: "none"}) || c.Health.Validate() == nil)
}

type FileRequest struct {
	IIS              *IISBinding     `json:"iis,omitempty"`
	RetainVersions   int             `json:"retainVersions,omitempty"`
	Compose          *ComposeBinding `json:"compose,omitempty"`
	Binding          Binding         `json:"binding"`
	UnitID           string          `json:"unitId"`
	Operation        string          `json:"operation"`
	Platform         Platform        `json:"platform"`
	ArtifactSHA256   string          `json:"artifactSha256"`
	ArtifactSize     int64           `json:"artifactSize"`
	ExpectedRevision int64           `json:"expectedRevision"`
	IssuedAt         time.Time       `json:"issuedAt"`
	Deadline         time.Time       `json:"deadline"`
}

func (r FileRequest) Validate() error {
	b := r.Binding
	if r.IIS != nil && (r.Platform.OS != "windows" || !digestPattern.MatchString(r.IIS.ScopeSHA256) || r.IIS.Health.Kind != "http" || r.IIS.Health.Validate() != nil) {
		return ErrInvalid
	}
	if r.RetainVersions < 0 || r.RetainVersions > 20 || r.RetainVersions > 0 && r.Platform.OS != "linux" && r.IIS == nil {
		return ErrInvalid
	}
	if r.Compose != nil && (r.Platform.OS != "linux" || !r.Compose.valid()) {
		return ErrInvalid
	}
	if b.Protocol != FileProtocol {
		return ErrUnsupported
	}
	b.Protocol = Protocol
	if b.validate() != nil || !validID(r.UnitID) || r.Operation != ApplyFiles || !digestPattern.MatchString(r.ArtifactSHA256) || r.ArtifactSize < 1 || r.ArtifactSize > artifactzip.MaxBytes || r.ExpectedRevision < 0 || r.ExpectedRevision >= 128 || !r.Platform.valid() || !validTime(r.IssuedAt) || !validTime(r.Deadline) || !r.Deadline.After(r.IssuedAt) || r.Deadline.Sub(r.IssuedAt) > MaxFileDuration {
		return ErrInvalid
	}
	return nil
}
func DecodeFileRequest(raw []byte) (FileRequest, error) {
	var q FileRequest
	if err := decode(raw, &q); err != nil {
		return q, err
	}
	return q, q.Validate()
}
func (r FileRequest) Digest() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	r.IssuedAt, r.Deadline = r.IssuedAt.UTC(), r.Deadline.UTC()
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

type FileGrant struct {
	Binding       Binding
	UnitID        string
	RequestSHA256 string
	Platform      Platform
	ExpiresAt     time.Time
}
type FileMessage struct {
	Type            string      `json:"type"`
	ConnectionEpoch int64       `json:"connectionEpoch"`
	Request         FileRequest `json:"request"`
}

func DecodeFileMessage(raw []byte) (FileMessage, error) {
	var m FileMessage
	if err := decode(raw, &m); err != nil {
		return m, err
	}
	if m.Type != FileStream || m.ConnectionEpoch < 1 {
		return m, ErrInvalid
	}
	return m, m.Request.Validate()
}

type FileReceipt struct {
	CurrentArtifactSHA256 string    `json:"currentArtifactSha256,omitempty"`
	Reason                string    `json:"reason,omitempty"`
	Retention             string    `json:"retention,omitempty"`
	Binding               Binding   `json:"binding"`
	RequestSHA256         string    `json:"requestSha256"`
	State                 State     `json:"state"`
	Revision              int64     `json:"revision"`
	ManifestSHA256        string    `json:"manifestSha256"`
	StartedAt             time.Time `json:"startedAt"`
	FinishedAt            time.Time `json:"finishedAt"`
	// A metadata reconciliation records when activation was observed. It does
	// not invent an execution completion time inside an expired lease.
	ConfirmedAt time.Time `json:"confirmedAt,omitzero"`
}

func (r FileReceipt) Validate(q FileRequest) error {
	digest, err := q.Digest()
	if err != nil {
		return err
	}
	if r.State == Failed {
		if q.Compose == nil && q.IIS == nil || r.Reason == "health_failed_removed" && r.CurrentArtifactSHA256 != "" || r.Reason == "health_failed_rolled_back" && !digestPattern.MatchString(r.CurrentArtifactSHA256) || (r.Reason != "health_failed_removed" && r.Reason != "health_failed_rolled_back") || r.Retention != "" {
			return ErrInvalid
		}
	} else if r.State != Succeeded || r.CurrentArtifactSHA256 != "" || r.Reason != "" {
		return ErrInvalid
	}
	if q.RetainVersions == 0 && r.Retention != "" || r.State == Succeeded && q.RetainVersions > 0 && r.Retention != "complete" && r.Retention != "deferred" {
		return ErrInvalid
	}
	if r.Binding != q.Binding || r.RequestSHA256 != digest {
		return ErrDenied
	}
	if r.Revision != q.ExpectedRevision+1 || !digestPattern.MatchString(r.ManifestSHA256) || !validTime(r.StartedAt) || r.StartedAt.Before(q.IssuedAt) || !r.StartedAt.Before(q.Deadline) {
		return ErrInvalid
	}
	if r.ConfirmedAt.IsZero() {
		if !validTime(r.FinishedAt) || r.FinishedAt.Before(r.StartedAt) || !r.FinishedAt.Before(q.Deadline) {
			return ErrInvalid
		}
	} else if !validTime(r.ConfirmedAt) || r.ConfirmedAt.Before(r.StartedAt) || !r.FinishedAt.IsZero() {
		return ErrInvalid
	}
	return nil
}
func DecodeFileReceipt(raw []byte, q FileRequest) (FileReceipt, error) {
	var r FileReceipt
	if err := decode(raw, &r); err != nil {
		return r, err
	}
	return r, r.Validate(q)
}

func (r FileRequest) Authorize(now time.Time, g FileGrant) error {
	digest, err := r.Digest()
	if err != nil {
		return err
	}
	if r.Binding != g.Binding || r.UnitID != g.UnitID || digest != g.RequestSHA256 || r.Platform != g.Platform {
		return ErrDenied
	}
	if now.Before(r.IssuedAt) || !now.Before(r.Deadline) || !now.Before(g.ExpiresAt) || g.ExpiresAt.Before(r.Deadline) {
		return ErrExpired
	}
	return nil
}
