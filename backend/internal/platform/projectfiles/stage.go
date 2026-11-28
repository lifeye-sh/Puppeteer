// Package projectfiles prepares isolated release candidates and maintains a
// local file-version selector. It does not run scripts or authorize remote actors.
package projectfiles

import (
	"errors"
	"regexp"
)

var (
	ErrInvalid     = errors.New("invalid file release request or manifest")
	ErrConflict    = errors.New("file release conflict or duplicate attempt")
	ErrIntegrity   = errors.New("release candidate integrity mismatch")
	ErrUncertain   = errors.New("file operation outcome or durability is uncertain; reconciliation required")
	ErrUnsupported = errors.New("file release operation is unsupported on this platform")
	idPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	hashPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const manifestLimit = 16 << 20

type Input struct {
	AttemptID      string `json:"attemptId"`
	ArtifactSHA256 string `json:"artifactSha256"`
}
type Receipt struct {
	Input
	ManifestSHA256 string `json:"manifestSha256"`
	ExpandedSize   int64  `json:"expandedSize"`
	FileCount      int    `json:"fileCount"`
	EntryCount     int    `json:"entryCount"`
}
type Entry struct {
	Path      string `json:"path"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
	Mode      uint32 `json:"mode"`
	SHA256    string `json:"sha256"`
}
type Manifest struct {
	Version int `json:"version"`
	Input
	Entries []Entry `json:"entries"`
}

func (in Input) valid() bool {
	return idPattern.MatchString(in.AttemptID) && in.AttemptID != "00000000-0000-0000-0000-000000000000" && hashPattern.MatchString(in.ArtifactSHA256)
}

// Candidate is relative to the caller-provided private staging root. It is not
// the live deployment directory and must not be treated as an activation result.
func (r Receipt) Candidate() string { return "stage-" + r.AttemptID }
