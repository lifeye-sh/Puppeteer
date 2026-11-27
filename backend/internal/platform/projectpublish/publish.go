// Package projectpublish copies verified private candidates into root-owned,
// service-group-readable versions. It neither selects nor starts a release.
package projectpublish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"regexp"

	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfiles"
)

var (
	ErrInvalid     = errors.New("invalid publication request or directory")
	ErrDenied      = errors.New("publication requires root and a non-root application identity")
	ErrConflict    = errors.New("publication scope conflict or duplicate version")
	ErrIntegrity   = errors.New("published version integrity mismatch")
	ErrUncertain   = errors.New("publication durability requires explicit confirmation")
	ErrUnsupported = errors.New("application publication requires Linux")
)

const metadataLimit = 16 << 20
const bindingFile = ".binding.json"
const pendingDirectory = ".pending"
const manifestFile = "publication.json"

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Binding struct {
	Owner projectfiles.ReleaseOwner `json:"owner"`
	UID   uint32                    `json:"uid"`
	GID   uint32                    `json:"gid"`
}
type Receipt struct {
	Binding        Binding              `json:"binding"`
	Source         projectfiles.Receipt `json:"source"`
	ManifestSHA256 string               `json:"manifestSha256"`
}
type manifest struct {
	Version int                   `json:"version"`
	Binding Binding               `json:"binding"`
	Source  projectfiles.Receipt  `json:"source"`
	Files   projectfiles.Manifest `json:"files"`
}

func validID(s string) bool {
	return idPattern.MatchString(s) && s != "00000000-0000-0000-0000-000000000000"
}
func (b Binding) valid() bool {
	return validID(b.Owner.ProjectID) && validID(b.Owner.UnitID) && b.UID > 0 && b.GID > 0 && b.UID < 1<<31 && b.GID < 1<<31
}
func (b Binding) Directory() string { return "unit-" + b.Owner.UnitID }
func validSource(r projectfiles.Receipt) bool {
	return validID(r.AttemptID) && hashPattern.MatchString(r.ArtifactSHA256) && hashPattern.MatchString(r.ManifestSHA256) && r.FileCount >= 1 && r.EntryCount >= r.FileCount && r.EntryCount <= artifactzip.MaxEntries && r.ExpandedSize >= 0 && r.ExpandedSize <= artifactzip.MaxExpandedBytes
}
func (r Receipt) valid() bool {
	return r.Binding.valid() && validSource(r.Source) && hashPattern.MatchString(r.ManifestSHA256)
}
func (r Receipt) Directory() string { return "release-" + r.Source.AttemptID }
func (r Receipt) Payload() string   { return r.Directory() + "/payload" }
func digest(b []byte) string        { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// Include implicit directories without expanding the stored source manifest.
func expected(m projectfiles.Manifest, r projectfiles.Receipt) (map[string]projectfiles.Entry, error) {
	if !validSource(r) || m.Version != 1 || m.Input != r.Input || len(m.Entries) != r.EntryCount {
		return nil, ErrIntegrity
	}
	out := map[string]projectfiles.Entry{"payload": {Directory: true, Mode: 0550}}
	var expanded int64
	files := 0
	for i, e := range m.Entries {
		if !artifactzip.PortableName(e.Path) || i > 0 && m.Entries[i-1].Path >= e.Path || e.Size < 0 || e.Size > artifactzip.MaxExpandedBytes {
			return nil, ErrIntegrity
		}
		if e.Directory {
			if e.Mode != 0700 || e.Size != 0 || e.SHA256 != "" {
				return nil, ErrIntegrity
			}
			e.Mode = 0550
		} else {
			if e.Mode != 0600 && e.Mode != 0700 || !hashPattern.MatchString(e.SHA256) {
				return nil, ErrIntegrity
			}
			expanded += e.Size
			files++
			if e.Mode == 0700 {
				e.Mode = 0550
			} else {
				e.Mode = 0440
			}
		}
		name := "payload/" + e.Path
		if old, ok := out[name]; ok && (!old.Directory || !e.Directory) {
			return nil, ErrIntegrity
		}
		out[name] = e
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if old, ok := out[p]; ok && !old.Directory {
				return nil, ErrIntegrity
			}
			out[p] = projectfiles.Entry{Directory: true, Mode: 0550}
		}
	}
	if expanded != r.ExpandedSize || files != r.FileCount {
		return nil, ErrIntegrity
	}
	return out, nil
}
