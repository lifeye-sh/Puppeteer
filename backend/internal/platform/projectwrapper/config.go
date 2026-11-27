// Package projectwrapper defines the immutable input of the Windows console
// service wrapper. Configuration is generated locally from an approved release.
package projectwrapper

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectscm"
	"regexp"
	"strings"
)

var ErrInvalid = errors.New("invalid Windows application wrapper configuration")
var ErrIntegrity = errors.New("Windows application wrapper configuration or payload changed")

const MaxConfigBytes = 2 << 20

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type Config struct {
	Version          int                           `json:"version"`
	Binding          projectpublish.WindowsBinding `json:"binding"`
	Name             string                        `json:"name"`
	Publication      projectpublish.WindowsReceipt `json:"publication"`
	Files            projectfiles.Manifest         `json:"files"`
	Executable       string                        `json:"executable"`
	WorkingDirectory string                        `json:"workingDirectory"`
	Arguments        []string                      `json:"arguments"`
	Environment      []string                      `json:"environment"`
	MaxProcesses     uint32                        `json:"maxProcesses"`
}

func (c Config) ServiceName() string {
	return (projectscm.Identity{ProjectID: c.Binding.Owner.ProjectID, UnitID: c.Binding.Owner.UnitID, Name: c.Name}).ServiceName()
}
func (c Config) Validate() error {
	if e := c.Program().Validate(); e != nil {
		return e
	}
	if c.Version != 1 || c.Binding.Validate() != nil || !strings.HasPrefix(c.Binding.ReaderSID, "S-1-5-80-") || !namePattern.MatchString(c.Name) || c.Publication.Binding != c.Binding || !hashPattern.MatchString(c.Publication.ManifestSHA256) || c.Files.Version != 1 || c.Files.Input != c.Publication.Source.Input || c.MaxProcesses < 1 || c.MaxProcesses > 128 || len(c.Arguments) > 64 || len(c.Environment) > 128 || !artifactzip.PortableName(c.Executable) || !strings.HasSuffix(strings.ToLower(c.Executable), ".exe") || c.WorkingDirectory != "." && !artifactzip.PortableName(c.WorkingDirectory) {
		return ErrInvalid
	}
	raw, e := json.Marshal(c.Files)
	if e != nil {
		return ErrInvalid
	}
	sum := sha256.Sum256(raw)
	source := c.Publication.Source
	id, e := uuid.Parse(source.AttemptID)
	if e != nil || id == uuid.Nil || id.String() != source.AttemptID {
		return ErrInvalid
	}
	if !hashPattern.MatchString(source.ArtifactSHA256) || hex.EncodeToString(sum[:]) != source.ManifestSHA256 || source.EntryCount != len(c.Files.Entries) || source.EntryCount < 1 || source.EntryCount > artifactzip.MaxEntries {
		return ErrIntegrity
	}
	found, workdir := false, c.WorkingDirectory == "."
	var expanded int64
	files := 0
	for i, entry := range c.Files.Entries {
		if !artifactzip.PortableName(entry.Path) || i > 0 && c.Files.Entries[i-1].Path >= entry.Path || entry.Size < 0 || entry.Size > artifactzip.MaxExpandedBytes {
			return ErrInvalid
		}
		if entry.Directory {
			if entry.Size != 0 || entry.SHA256 != "" || entry.Mode != 0700 {
				return ErrInvalid
			}
		} else {
			if !hashPattern.MatchString(entry.SHA256) || entry.Mode != 0600 && entry.Mode != 0700 {
				return ErrInvalid
			}
			expanded += entry.Size
			files++
		}
		if entry.Path == c.Executable && !entry.Directory {
			found = true
		}
		if entry.Directory && entry.Path == c.WorkingDirectory || strings.HasPrefix(entry.Path, c.WorkingDirectory+"/") {
			workdir = true
		}
	}
	if !found || !workdir || files != source.FileCount || expanded != source.ExpandedSize || expanded > artifactzip.MaxExpandedBytes {
		return ErrIntegrity
	}
	return nil
}
func (c Config) Encode() ([]byte, string, error) {
	if e := c.Validate(); e != nil {
		return nil, "", e
	}
	raw, e := json.Marshal(c)
	if e != nil || len(raw) > MaxConfigBytes {
		return nil, "", ErrInvalid
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}
func Decode(raw []byte, expected string) (Config, error) {
	var c Config
	if len(raw) == 0 || len(raw) > MaxConfigBytes || !hashPattern.MatchString(expected) {
		return c, ErrInvalid
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != expected {
		return c, ErrIntegrity
	}
	if json.Unmarshal(raw, &c) != nil {
		return Config{}, ErrInvalid
	}
	canonical, _, e := c.Encode()
	if e != nil || !bytes.Equal(raw, canonical) {
		return Config{}, ErrInvalid
	}
	return c, nil
}
