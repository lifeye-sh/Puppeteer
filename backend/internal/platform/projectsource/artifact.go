package projectsource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"puppeteer/backend/internal/platform/artifactzip"
	"regexp"
	"strings"
	"time"
)

var segment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
var commit = regexp.MustCompile(`^[0-9a-f]{40}$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Selection struct {
	Repository   string `json:"repository"`
	RunID        int64  `json:"runId"`
	ArtifactID   int64  `json:"artifactId"`
	CommitSHA    string `json:"commitSha"`
	Job          string `json:"job"`
	ArtifactPath string `json:"artifactPath"`
	SHA256       string `json:"sha256"`
	BuildID      string `json:"buildId,omitempty"`
	WorkflowSHA  string `json:"workflowSha,omitempty"`
}
type Material struct {
	Data       []byte
	SHA256     string
	SourceKind string
	Selection  Selection
}

func segments(s string, max int) bool {
	p := strings.Split(s, "/")
	if len(p) == 0 || len(p) > max {
		return false
	}
	for _, v := range p {
		if !segment.MatchString(v) || v == "." || v == ".." {
			return false
		}
	}
	return true
}
func (s Selection) Validate(kind string) error {
	if s.BuildID != "" || s.WorkflowSHA != "" {
		if kind != "github" || !canonicalRequest(s.BuildID) || !ValidCommit(s.WorkflowSHA) {
			return ErrInvalid
		}
	}
	if s.RunID < 1 || !digest.MatchString(s.SHA256) {
		return ErrInvalid
	}
	switch kind {
	case "github":
		if !segments(s.Repository, 2) || len(strings.Split(s.Repository, "/")) != 2 || s.ArtifactID < 1 || !commit.MatchString(s.CommitSHA) || s.Job != "" || s.ArtifactPath != "" {
			return ErrInvalid
		}
	case "jenkins":
		if !segments(s.Job, 8) || !segments(s.ArtifactPath, 8) || !strings.HasSuffix(strings.ToLower(s.ArtifactPath), ".zip") || s.Repository != "" || s.CommitSHA != "" || s.ArtifactID != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
func (c *Client) metadata(ctx context.Context, route string, out any) error {
	raw, err := c.get(ctx, route, maxMetadata, false)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return ErrRemote
	}
	return nil
}
func (c *Client) Fetch(ctx context.Context, s Selection) (Material, error) {
	var out Material
	if c == nil || s.Validate(c.kind) != nil {
		return out, ErrInvalid
	}
	// One deadline bounds the complete sequence, including repeated evidence.
	life, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var route string
	var expectedSize int64
	var err error
	if c.kind == "github" {
		route, expectedSize, err = c.github(life, s)
	} else {
		route, err = c.jenkins(life, s)
	}
	if err != nil {
		return out, err
	}
	data, err := c.get(life, route, MaxArtifactBytes, c.kind == "github")
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 || expectedSize > 0 && int64(len(data)) != expectedSize {
		clear(data)
		return out, ErrEvidence
	}
	if _, err = artifactzip.Walk(life, data, nil); err != nil {
		clear(data)
		return out, ErrEvidence
	}
	// A build may have been deleted, restarted or replaced during the download.
	if c.kind == "github" {
		_, _, err = c.github(life, s)
	} else {
		_, err = c.jenkins(life, s)
	}
	if err != nil {
		clear(data)
		return out, err
	}
	return Material{Data: data, SHA256: s.SHA256, SourceKind: c.kind, Selection: s}, nil
}
func (c *Client) github(ctx context.Context, s Selection) (string, int64, error) {
	base := "/repos/" + s.Repository + "/actions"
	var run struct {
		Title      string `json:"display_title"`
		Event      string `json:"event"`
		Attempt    int    `json:"run_attempt"`
		ID         int64  `json:"id"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		HeadSHA    string `json:"head_sha"`
		Repository struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repository"`
		HeadRepository struct {
			ID int64 `json:"id"`
		} `json:"head_repository"`
	}
	if err := c.metadata(ctx, fmt.Sprintf("%s/runs/%d", base, s.RunID), &run); err != nil {
		return "", 0, err
	}
	head := s.CommitSHA
	if s.BuildID == "" && strings.HasPrefix(run.Title, "NT release ") && run.Event == "workflow_dispatch" {
		return "", 0, ErrEvidence
	}
	if s.BuildID != "" {
		head = s.WorkflowSHA
		if run.Title != runTitle(s.BuildID, s.CommitSHA) || run.Event != "workflow_dispatch" || run.Attempt != 1 {
			return "", 0, ErrEvidence
		}
	}
	if run.ID != s.RunID || run.Status != "completed" || run.Conclusion != "success" || run.HeadSHA != head || run.Repository.ID < 1 || !strings.EqualFold(run.Repository.FullName, s.Repository) || run.HeadRepository.ID != run.Repository.ID {
		return "", 0, ErrEvidence
	}
	var artifact struct {
		ID       int64  `json:"id"`
		Expired  *bool  `json:"expired"`
		Size     int64  `json:"size_in_bytes"`
		Digest   string `json:"digest"`
		Workflow struct {
			ID               int64  `json:"id"`
			RepositoryID     int64  `json:"repository_id"`
			HeadRepositoryID int64  `json:"head_repository_id"`
			HeadSHA          string `json:"head_sha"`
		} `json:"workflow_run"`
	}
	prefix := fmt.Sprintf("%s/artifacts/%d", base, s.ArtifactID)
	if err := c.metadata(ctx, prefix, &artifact); err != nil {
		return "", 0, err
	}
	if artifact.ID != s.ArtifactID || artifact.Expired == nil || *artifact.Expired || artifact.Size < 1 || artifact.Size > MaxArtifactBytes || artifact.Digest != "sha256:"+s.SHA256 || artifact.Workflow.ID != s.RunID || artifact.Workflow.RepositoryID != run.Repository.ID || artifact.Workflow.HeadRepositoryID != run.Repository.ID || artifact.Workflow.HeadSHA != head {
		return "", 0, ErrEvidence
	}
	return prefix + "/zip", artifact.Size, nil
}
func (c *Client) jenkins(ctx context.Context, s Selection) (string, error) {
	base := ""
	for _, part := range strings.Split(s.Job, "/") {
		base += "/job/" + part
	}
	base += fmt.Sprintf("/%d", s.RunID)
	var build struct {
		Number    int64  `json:"number"`
		Building  *bool  `json:"building"`
		Result    string `json:"result"`
		Artifacts []struct {
			RelativePath string `json:"relativePath"`
		} `json:"artifacts"`
	}
	if err := c.metadata(ctx, base+"/api/json", &build); err != nil {
		return "", err
	}
	if build.Number != s.RunID || build.Building == nil || *build.Building || build.Result != "SUCCESS" || len(build.Artifacts) > 1000 {
		return "", ErrEvidence
	}
	count := 0
	for _, a := range build.Artifacts {
		if a.RelativePath == s.ArtifactPath {
			count++
		}
	}
	if count != 1 {
		return "", ErrEvidence
	}
	return base + "/artifact/" + s.ArtifactPath, nil
}
