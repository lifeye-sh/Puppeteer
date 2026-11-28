// Package wincontainer defines the Windows Docker Engine release contract.
package wincontainer

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"regexp"
	"strings"
	"time"
)

const Stream = "project.windows-container.v1"

var ErrInvalid = errors.New("invalid Windows container release")
var hash = regexp.MustCompile("^[a-f0-9]{64}$")
var repository = regexp.MustCompile("^[a-z0-9]+(?:[.:-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)+$")
var envName = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,63}$")

type Scope struct {
	ProjectID  string `json:"projectId"`
	UnitID     string `json:"unitId"`
	Repository string `json:"repository"`
	HostPort   int    `json:"hostPort,omitempty"`
	AllowData  bool   `json:"allowData,omitempty"`
}

func ID(s string) bool { v, e := uuid.Parse(s); return e == nil && v != uuid.Nil && v.String() == s }
func (s Scope) Valid() bool {
	return ID(s.ProjectID) && ID(s.UnitID) && len(s.Repository) <= 240 && repository.MatchString(s.Repository) && (s.HostPort == 0 || s.HostPort >= 1024 && s.HostPort <= 65535)
}

type Manifest struct {
	Format        string            `json:"format"`
	Image         string            `json:"image"`
	Isolation     string            `json:"isolation"`
	ContainerPort int               `json:"containerPort,omitempty"`
	Data          bool              `json:"data,omitempty"` // Dedicated named volume mounted at C:\data.
	Environment   map[string]string `json:"environment,omitempty"`
}

func (m Manifest) Valid(s Scope) bool {
	repo, _, _ := strings.Cut(m.Image, "@")
	return s.Valid() && m.validManifest() && repo == s.Repository && (!m.Data || s.AllowData) && (m.ContainerPort == 0) == (s.HostPort == 0)
}
func (m Manifest) validManifest() bool {
	repo, d, ok := strings.Cut(m.Image, "@sha256:")
	if m.Format != "nt-windows-container-v1" || !ok || len(repo) > 240 || !repository.MatchString(repo) || !hash.MatchString(d) || (m.Isolation != "hyperv" && m.Isolation != "process") || m.ContainerPort < 0 || m.ContainerPort > 65535 || len(m.Environment) > 24 {
		return false
	}
	for key, v := range m.Environment {
		if !envName.MatchString(key) || len(v) > 512 || strings.ContainsAny(v, "\x00\r\n") {
			return false
		}
	}
	return true
}
func ReadManifest(data []byte, digest string) (Manifest, error) {
	var m Manifest
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != digest {
		return m, ErrInvalid
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) != 1 {
		return m, ErrInvalid
	}
	f := z.File[0]
	if f.Name != "windows-container.json" || !f.Mode().IsRegular() || f.UncompressedSize64 > 8192 {
		return m, ErrInvalid
	}
	r, e := f.Open()
	if e != nil {
		return m, e
	}
	defer r.Close()
	raw, e := io.ReadAll(io.LimitReader(r, 8193))
	if e != nil || len(raw) > 8192 {
		return m, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(&struct{}{}) != io.EOF {
		return m, ErrInvalid
	}
	if !m.validManifest() {
		return m, ErrInvalid
	}
	return m, nil
}

type Message struct {
	Type              string    `json:"type"`
	QueryID           string    `json:"queryId"`
	RunID             string    `json:"runId"`
	PlanID            string    `json:"planId"`
	AgentID           string    `json:"agentId"`
	AssetID           string    `json:"assetId"`
	Scope             Scope     `json:"scope"`
	Epoch             int64     `json:"epoch"`
	Deadline          time.Time `json:"deadline"`
	Action            string    `json:"action"`
	Manifest          Manifest  `json:"manifest"`
	Snapshot          string    `json:"snapshot"`
	CandidateSnapshot string    `json:"candidateSnapshot"`
	Previous          string    `json:"previous,omitempty"` // Currently serving container's release UUID.
	Candidate         string    `json:"candidate"`          // Run ID for deploy, previous healthy release ID for rollback.
}

func (m Message) Valid(now time.Time) bool {
	if m.Type != Stream || m.Epoch < 1 || !m.Deadline.After(now) || m.Deadline.After(now.Add(4*time.Minute)) {
		return false
	}
	for _, id := range []string{m.QueryID, m.RunID, m.PlanID, m.AssetID, m.AgentID, m.Candidate} {
		if !ID(id) {
			return false
		}
	}
	if !m.Manifest.Valid(m.Scope) || !hash.MatchString(m.Snapshot) || !hash.MatchString(m.CandidateSnapshot) ||
		m.Previous != "" && !ID(m.Previous) || m.Candidate == m.Previous {
		return false
	}
	switch m.Action {
	case "check", "deploy":
		return m.Candidate == m.RunID && m.CandidateSnapshot == m.Snapshot
	case "rollback":
		return m.Previous != "" && m.RunID != m.Candidate
	default:
		return false
	}
}

type Receipt struct {
	QueryID    string `json:"queryId"`
	RunID      string `json:"runId"`
	State      string `json:"state"`
	Reason     string `json:"reason"`
	HostBuild  string `json:"hostBuild,omitempty"`
	ImageBuild string `json:"imageBuild,omitempty"`
}

func (r Receipt) Valid(m Message) bool {
	if r.QueryID != m.QueryID || r.RunID != m.RunID || len(r.HostBuild) > 64 || len(r.ImageBuild) > 64 {
		return false
	}
	switch r.State {
	case "succeeded":
		return r.Reason == "compatible" && m.Action == "check" || r.Reason == "healthy" && m.Action != "check"
	case "failed":
		return r.Reason == "incompatible" || r.Reason == "image_unavailable" || r.Reason == "isolation_unavailable" || r.Reason == "restored" || r.Reason == "removed"
	case "unknown":
		return r.Reason == "inspect_required"
	}
	return false
}
