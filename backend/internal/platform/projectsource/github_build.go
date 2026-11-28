package projectsource

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

//go:embed nt-release.yml
var releaseWorkflow string

var ErrBuildRejected = errors.New("workflow dispatch rejected")

var workflowName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,90}\.ya?ml$`)

func ValidWorkflow(file, tag string) bool {
	return workflowName.MatchString(file) && segment.MatchString(tag) && !strings.Contains(tag, "..") && !strings.HasSuffix(tag, ".") && !strings.HasSuffix(tag, ".lock")
}
func ValidCommit(sha string) bool { return commit.MatchString(sha) }

type GitHubBuild struct {
	*Client
	repo, file, tag, commit string
	WorkflowSHA             string
	SubmittedAt             time.Time
}

func NewGitHubBuild(repo, file, tag, sha, workflowSHA, token string) (*GitHubBuild, error) {
	if !segments(repo, 2) || strings.Count(repo, "/") != 1 || !ValidWorkflow(file, tag) || !ValidCommit(sha) || workflowSHA != "" && !ValidCommit(workflowSHA) || token == "" {
		return nil, ErrInvalid
	}
	c, err := NewGitHub(token)
	if err != nil {
		return nil, err
	}
	return &GitHubBuild{Client: c, repo: repo, file: file, tag: tag, commit: sha, WorkflowSHA: workflowSHA}, nil
}
func (g *GitHubBuild) basePath() string     { return "/repos/" + g.repo }
func (g *GitHubBuild) workflowPath() string { return ".github/workflows/" + g.file }
func canonicalRequest(id string) bool {
	v, e := uuid.Parse(id)
	return e == nil && v != uuid.Nil && v.String() == id
}
func runTitle(id, sha string) string { return "NT release " + id + " " + sha }

func (g *GitHubBuild) CheckBuildJob(ctx context.Context, _ string) error {
	g.WorkflowSHA = ""
	base := g.basePath()
	var release struct {
		Tag       string `json:"tag_name"`
		Immutable bool   `json:"immutable"`
		Draft     bool   `json:"draft"`
	}
	if err := g.metadata(ctx, base+"/releases/tags/"+g.tag, &release); err != nil {
		return err
	}
	if !release.Immutable || release.Draft || release.Tag != g.tag {
		return ErrEvidence
	}
	var ref struct {
		Ref    string                     `json:"ref"`
		Object struct{ Type, SHA string } `json:"object"`
	}
	if err := g.metadata(ctx, base+"/git/ref/tags/"+g.tag, &ref); err != nil {
		return err
	}
	if ref.Ref != "refs/tags/"+g.tag || !ValidCommit(ref.Object.SHA) {
		return ErrEvidence
	}
	if ref.Object.Type == "tag" {
		var tag struct {
			Tag    string
			Object struct{ Type, SHA string }
		}
		if err := g.metadata(ctx, base+"/git/tags/"+ref.Object.SHA, &tag); err != nil {
			return err
		}
		if tag.Tag != g.tag {
			return ErrEvidence
		}
		ref.Object = tag.Object
	}
	if ref.Object.Type != "commit" || !ValidCommit(ref.Object.SHA) {
		return ErrEvidence
	}
	// GitHub dispatch accepts a short tag name. Refuse ambiguous names.
	r, err := g.request(ctx, http.MethodGet, base+"/git/ref/heads/"+g.tag, nil, nil)
	if err != nil {
		return err
	}
	res, err := g.http.Do(r)
	if err != nil {
		return ErrRemote
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		return ErrEvidence
	}
	var selected struct{ SHA string }
	if err := g.metadata(ctx, base+"/git/commits/"+g.commit, &selected); err != nil {
		return err
	}
	if selected.SHA != g.commit {
		return ErrEvidence
	}
	var file struct{ Type, Path, Content, Encoding string }
	if err := g.query(ctx, base+"/contents/"+g.workflowPath(), url.Values{"ref": {ref.Object.SHA}}, &file); err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil || file.Type != "file" || file.Path != g.workflowPath() || file.Encoding != "base64" || strings.ReplaceAll(string(raw), "\r\n", "\n") != strings.ReplaceAll(releaseWorkflow, "\r\n", "\n") {
		return ErrEvidence
	}
	g.WorkflowSHA = ref.Object.SHA
	return nil
}
func (g *GitHubBuild) StartBuild(ctx context.Context, _, id string) (int64, error) {
	if !canonicalRequest(id) || !ValidCommit(g.WorkflowSHA) {
		return 0, ErrInvalid
	}
	body, err := json.Marshal(map[string]any{"ref": g.tag, "inputs": map[string]string{"nt_request": id, "commit_sha": g.commit}})
	if err != nil {
		return 0, err
	}
	r, err := g.request(ctx, "POST", g.basePath()+"/actions/workflows/"+g.file+"/dispatches", nil, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := g.http.Do(r)
	if err != nil {
		return 0, ErrRemote
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return 0, ErrBuildRejected
	}
	raw, err := read(res, 16384)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"workflow_run_id"`
	}
	if json.Unmarshal(raw, &out) != nil || out.ID < 1 || out.ID > 9007199254740991 {
		return 0, ErrEvidence
	}
	return out.ID, nil
}

type githubRun struct {
	ID                              int64
	Attempt                         int `json:"run_attempt"`
	Event, Path, Status, Conclusion string
	Title                           string `json:"display_title"`
	HeadSHA                         string `json:"head_sha"`
	Repository                      struct {
		ID       int64
		FullName string `json:"full_name"`
	}
	HeadRepository struct{ ID int64 } `json:"head_repository"`
}

func (g *GitHubBuild) ObserveBuild(ctx context.Context, _, id string, queue, number int64) (BuildStatus, error) {
	if !canonicalRequest(id) || !ValidCommit(g.WorkflowSHA) || queue < 0 || number < 0 || number != 0 && number != queue {
		return BuildStatus{}, ErrInvalid
	}
	base := g.basePath() + "/actions"
	title := runTitle(id, g.commit)
	if queue == 0 {
		var list struct {
			Total int         `json:"total_count"`
			Runs  []githubRun `json:"workflow_runs"`
		}
		q := url.Values{"head_sha": {g.WorkflowSHA}, "event": {"workflow_dispatch"}, "per_page": {"100"}}
		if !g.SubmittedAt.IsZero() {
			q.Set("created", g.SubmittedAt.Add(-5*time.Minute).UTC().Format(time.RFC3339)+".."+g.SubmittedAt.Add(5*time.Minute).UTC().Format(time.RFC3339))
		}
		if err := g.query(ctx, base+"/workflows/"+g.file+"/runs", q, &list); err != nil {
			return BuildStatus{}, err
		}
		// No guess when the bounded window omits candidates.
		if list.Total != len(list.Runs) || list.Total > 100 {
			return BuildStatus{}, ErrEvidence
		}
		for _, v := range list.Runs {
			if v.Title == title {
				if queue != 0 || v.ID < 1 {
					return BuildStatus{}, ErrEvidence
				}
				queue = v.ID
			}
		}
	}
	if queue < 1 || queue > 9007199254740991 {
		return BuildStatus{}, ErrEvidence
	}
	var v githubRun
	if err := g.metadata(ctx, fmt.Sprintf("%s/runs/%d", base, queue), &v); err != nil {
		return BuildStatus{}, err
	}
	if v.ID != queue || v.Attempt != 1 || v.Title != title || v.HeadSHA != g.WorkflowSHA || v.Path != g.workflowPath() || v.Event != "workflow_dispatch" || v.Repository.ID < 1 || v.Repository.ID != v.HeadRepository.ID || !strings.EqualFold(v.Repository.FullName, g.repo) {
		return BuildStatus{}, ErrEvidence
	}
	out := BuildStatus{QueueID: queue, Number: queue}
	switch v.Status {
	case "queued", "requested", "pending", "waiting":
		out.State = "queued"
		out.Number = 0
	case "in_progress":
		out.State = "running"
	case "completed":
		switch v.Conclusion {
		case "success":
			out.State = "succeeded"
		case "cancelled":
			out.State = "cancelled"
		case "failure", "timed_out", "action_required", "skipped", "neutral", "stale", "startup_failure":
			out.State = "failed"
		default:
			return BuildStatus{}, ErrEvidence
		}
	default:
		return BuildStatus{}, ErrEvidence
	}
	return out, nil
}
func (g *GitHubBuild) CancelBuild(ctx context.Context, job, id string, queue, number int64) error {
	status, err := g.ObserveBuild(ctx, job, id, queue, number)
	if err != nil {
		return err
	}
	if status.State != "queued" && status.State != "running" {
		return nil
	}
	r, err := g.request(ctx, "POST", fmt.Sprintf("%s/actions/runs/%d/cancel", g.basePath(), status.QueueID), nil, nil)
	if err != nil {
		return err
	}
	res, err := g.http.Do(r)
	if err != nil {
		return ErrRemote
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		return ErrRemote
	}
	return nil
}
func (g *GitHubBuild) BuildLog(ctx context.Context, job, id string, queue, number int64) (BuildLog, error) {
	v, err := g.ObserveBuild(ctx, job, id, queue, number)
	if err != nil {
		return BuildLog{}, err
	}
	data, err := g.get(ctx, fmt.Sprintf("%s/actions/runs/%d/attempts/1/logs", g.basePath(), v.QueueID), maxMetadata, true)
	if err != nil {
		return BuildLog{}, err
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 200 {
		return BuildLog{}, ErrRemote
	}
	var out bytes.Buffer
	for _, f := range z.File {
		if f.FileInfo().IsDir() || !strings.HasSuffix(f.Name, ".txt") {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return BuildLog{}, ErrRemote
		}
		fmt.Fprintln(&out, f.Name)
		_, err = io.Copy(&out, io.LimitReader(in, int64(maxMetadata+1-out.Len())))
		in.Close()
		if err != nil {
			return BuildLog{}, ErrRemote
		}
		if out.Len() >= maxMetadata {
			return BuildLog{Text: "日志超过 1 MiB，请在 GitHub Actions 查看。", Truncated: true}, nil
		}
		out.WriteByte('\n')
	}
	if out.Len() == 0 {
		return BuildLog{}, ErrEvidence
	}
	return g.redactBuildLog(out.Bytes()), nil
}
