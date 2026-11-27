package projectsource

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

// The job must declare this string parameter. Jenkins persists it on both queue
// items and builds, so a lost POST response can be reconciled without resending.
const RequestParameter = "NT_RELEASE_REQUEST"

type BuildStatus struct {
	QueueID int64  `json:"queueId"`
	Number  int64  `json:"number"`
	State   string `json:"state"`
}
type buildAction struct {
	Parameters []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"parameters"`
}
type jenkinsBuild struct {
	Number   int64         `json:"number"`
	QueueID  int64         `json:"queueId"`
	Building *bool         `json:"building"`
	Result   string        `json:"result"`
	URL      string        `json:"url"`
	Actions  []buildAction `json:"actions"`
}
type queueItem struct {
	ID        int64 `json:"id"`
	Cancelled bool  `json:"cancelled"`
	Task      struct {
		URL string `json:"url"`
	} `json:"task"`
	Executable *struct {
		Number int64  `json:"number"`
		URL    string `json:"url"`
	} `json:"executable"`
	Actions []buildAction `json:"actions"`
}

func jobRoute(job string) string { return "/job/" + strings.ReplaceAll(job, "/", "/job/") }
func buildRequestValid(c *Client, job, request string) bool {
	id, err := uuid.Parse(request)
	return c != nil && c.kind == "jenkins" && segments(job, 8) && err == nil && id != uuid.Nil && id.String() == request
}
func hasRequest(actions []buildAction, request string) bool {
	count := 0
	for _, a := range actions {
		for _, p := range a.Parameters {
			if p.Name == RequestParameter {
				v, ok := p.Value.(string)
				if !ok || v != request {
					return false
				}
				count++
			}
		}
	}
	return count == 1
}

// URL fields are evidence only. They are never used as network destinations.
func (c *Client) matchesURL(raw, route string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == c.base.Scheme && u.Host == c.base.Host && u.Path == c.base.Path+route && u.RawPath == "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}
func (c *Client) request(ctx context.Context, method, route string, query url.Values, body io.Reader) (*http.Request, error) {
	u := *c.base
	u.Path += route
	u.RawQuery = query.Encode()
	r, e := http.NewRequestWithContext(ctx, method, u.String(), body)
	if e != nil {
		return nil, ErrRemote
	}
	c.authorizeRequest(r)
	return r, nil
}
func (c *Client) query(ctx context.Context, route string, q url.Values, out any) error {
	r, e := c.request(ctx, http.MethodGet, route, q, nil)
	if e != nil {
		return e
	}
	res, e := c.http.Do(r)
	if e != nil {
		return ErrRemote
	}
	defer res.Body.Close()
	b, e := read(res, maxMetadata)
	if e != nil {
		return e
	}
	if json.Unmarshal(b, out) != nil {
		return ErrRemote
	}
	return nil
}
func (c *Client) CheckBuildJob(ctx context.Context, job string) error {
	if c == nil || c.kind != "jenkins" || !segments(job, 8) {
		return ErrInvalid
	}
	var info struct {
		Class     string `json:"_class"`
		Buildable *bool  `json:"buildable"`
		URL       string `json:"url"`
		Property  []struct {
			Parameters []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"parameterDefinitions"`
		} `json:"property"`
	}
	if e := c.query(ctx, jobRoute(job)+"/api/json", nil, &info); e != nil {
		return e
	}
	if info.Buildable == nil || !*info.Buildable || !c.matchesURL(info.URL, jobRoute(job)+"/") || (info.Class != "hudson.model.FreeStyleProject" && info.Class != "org.jenkinsci.plugins.workflow.job.WorkflowJob") {
		return ErrEvidence
	}
	n := 0
	for _, p := range info.Property {
		for _, d := range p.Parameters {
			if d.Name == RequestParameter {
				if d.Type != "StringParameterDefinition" {
					return ErrEvidence
				}
				n++
			}
		}
	}
	if n != 1 {
		return ErrEvidence
	}
	return nil
}

var crumbName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,99}$`)

// Use API tokens or fetch a session-bound crumb. Never disable CSRF protection.
func (c *Client) post(ctx context.Context, route string, form url.Values) (*http.Response, error) {
	req, e := c.request(ctx, http.MethodPost, route, nil, strings.NewReader(form.Encode()))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cr, e := c.request(ctx, http.MethodGet, "/crumbIssuer/api/json", nil, nil)
	if e != nil {
		return nil, e
	}
	res, e := c.http.Do(cr)
	if e != nil {
		return nil, ErrRemote
	}
	if res.StatusCode == http.StatusOK {
		b, e := read(res, 16384)
		res.Body.Close()
		if e != nil {
			return nil, e
		}
		var v struct {
			Field string `json:"crumbRequestField"`
			Value string `json:"crumb"`
		}
		if json.Unmarshal(b, &v) != nil || !crumbName.MatchString(v.Field) || !strings.Contains(strings.ToLower(v.Field), "crumb") || len(v.Value) < 1 || len(v.Value) > 4096 || strings.ContainsAny(v.Value, "\r\n\x00") {
			return nil, ErrRemote
		}
		req.Header.Set(v.Field, v.Value)
	} else {
		status := res.StatusCode
		res.Body.Close()
		if status != 404 {
			return nil, ErrRemote
		}
	}
	// One POST only. No redirects, retry middleware or idempotency HTTP header.
	res, e = c.http.Do(req)
	if e != nil {
		return nil, ErrRemote
	}
	return res, nil
}
func (c *Client) StartBuild(ctx context.Context, job, request string) (int64, error) {
	if !buildRequestValid(c, job, request) {
		return 0, ErrInvalid
	}
	res, e := c.post(ctx, jobRoute(job)+"/buildWithParameters", url.Values{RequestParameter: {request}})
	if e != nil {
		return 0, e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return 0, ErrRemote
	}
	loc, e := res.Location()
	if e != nil {
		return 0, ErrRemote
	}
	prefix := c.base.Path + "/queue/item/"
	if !strings.HasPrefix(loc.Path, prefix) || !strings.HasSuffix(loc.Path, "/") {
		return 0, ErrEvidence
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(loc.Path, prefix), "/")
	id, e := strconv.ParseInt(raw, 10, 64)
	if e != nil || id < 1 || raw != strconv.FormatInt(id, 10) || !c.matchesURL(loc.String(), fmt.Sprintf("/queue/item/%d/", id)) {
		return 0, ErrEvidence
	}
	return id, nil
}
func (c *Client) readBuild(ctx context.Context, job, request string, queue, number int64) (BuildStatus, error) {
	var b jenkinsBuild
	if number < 1 {
		return BuildStatus{}, ErrInvalid
	}
	route := fmt.Sprintf("%s/%d/", jobRoute(job), number)
	if e := c.query(ctx, route+"api/json", nil, &b); e != nil {
		return BuildStatus{}, e
	}
	if b.Number != number || b.QueueID < 1 || queue > 0 && b.QueueID != queue || b.Building == nil || !c.matchesURL(b.URL, route) || !hasRequest(b.Actions, request) {
		return BuildStatus{}, ErrEvidence
	}
	out := BuildStatus{QueueID: b.QueueID, Number: number, State: "running"}
	if !*b.Building {
		switch b.Result {
		case "SUCCESS":
			out.State = "succeeded"
		case "FAILURE", "UNSTABLE", "NOT_BUILT":
			out.State = "failed"
		case "ABORTED":
			out.State = "cancelled"
		default:
			return BuildStatus{}, ErrEvidence
		}
	}
	return out, nil
}

// ObserveBuild can rediscover a lost queue response using the persisted request
// parameter. Searches are bounded; absence is unknown, never cancellation.
func (c *Client) ObserveBuild(ctx context.Context, job, request string, queue, number int64) (BuildStatus, error) {
	if !buildRequestValid(c, job, request) || queue < 0 || number < 0 {
		return BuildStatus{}, ErrInvalid
	}
	if number > 0 {
		return c.readBuild(ctx, job, request, queue, number)
	}
	var found *queueItem
	if queue > 0 {
		var q queueItem
		if e := c.query(ctx, fmt.Sprintf("/queue/item/%d/api/json", queue), nil, &q); e == nil {
			found = &q
		}
	} else {
		var all struct {
			Items []queueItem `json:"items"`
		}
		if e := c.query(ctx, "/queue/api/json", url.Values{"tree": {"items[id,cancelled,task[url],executable[number,url],actions[parameters[name,value]]]"}}, &all); e != nil {
			return BuildStatus{}, e
		}
		if len(all.Items) > 1000 {
			return BuildStatus{}, ErrEvidence
		}
		for i := range all.Items {
			q := &all.Items[i]
			if hasRequest(q.Actions, request) {
				if found != nil {
					return BuildStatus{}, ErrEvidence
				}
				found = q
			}
		}
	}
	if found != nil {
		q := *found
		if q.ID < 1 || queue > 0 && q.ID != queue || !hasRequest(q.Actions, request) || !c.matchesURL(q.Task.URL, jobRoute(job)+"/") {
			return BuildStatus{}, ErrEvidence
		}
		if q.Executable != nil {
			if !c.matchesURL(q.Executable.URL, fmt.Sprintf("%s/%d/", jobRoute(job), q.Executable.Number)) {
				return BuildStatus{}, ErrEvidence
			}
			return c.readBuild(ctx, job, request, q.ID, q.Executable.Number)
		}
		state := "queued"
		if q.Cancelled {
			state = "cancelled"
		}
		return BuildStatus{QueueID: q.ID, State: state}, nil
	}
	var recent struct {
		Builds []jenkinsBuild `json:"builds"`
	}
	if e := c.query(ctx, jobRoute(job)+"/api/json", url.Values{"tree": {"builds[number,queueId,actions[parameters[name,value]]]{0,100}"}}, &recent); e != nil {
		return BuildStatus{}, e
	}
	if len(recent.Builds) > 100 {
		return BuildStatus{}, ErrEvidence
	}
	n := int64(0)
	for _, b := range recent.Builds {
		if hasRequest(b.Actions, request) {
			if n != 0 || queue > 0 && b.QueueID != queue {
				return BuildStatus{}, ErrEvidence
			}
			n = b.Number
		}
	}
	if n == 0 {
		return BuildStatus{}, ErrEvidence
	}
	return c.readBuild(ctx, job, request, queue, n)
}
func (c *Client) CancelBuild(ctx context.Context, job, request string, queue, number int64) error {
	status, e := c.ObserveBuild(ctx, job, request, queue, number)
	if e != nil {
		return e
	}
	var route string
	form := url.Values{}
	switch status.State {
	case "queued":
		route = "/queue/cancelItem"
		form.Set("id", strconv.FormatInt(status.QueueID, 10))
	case "running":
		route = fmt.Sprintf("%s/%d/stop", jobRoute(job), status.Number)
	default:
		return nil
	}
	res, e := c.post(ctx, route, form)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 302 && res.StatusCode != 303 {
		return ErrRemote
	}
	return nil // Acceptance is not proof of termination. Observe again separately.
}

type BuildLog struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (c *Client) BuildLog(ctx context.Context, job, request string, queue, number int64) (BuildLog, error) {
	if !buildRequestValid(c, job, request) || number < 1 {
		return BuildLog{}, ErrInvalid
	}
	if _, e := c.readBuild(ctx, job, request, queue, number); e != nil {
		return BuildLog{}, e
	}
	req, e := c.request(ctx, http.MethodGet, fmt.Sprintf("%s/%d/consoleText", jobRoute(job), number), nil, nil)
	if e != nil {
		return BuildLog{}, e
	}
	res, e := c.http.Do(req)
	if e != nil {
		return BuildLog{}, ErrRemote
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" {
		return BuildLog{}, ErrRemote
	}
	// Bound memory and redact before truncating. If input exceeds the bound,
	// withhold it rather than exposing a credential cut across the boundary.
	b, e := io.ReadAll(io.LimitReader(res.Body, maxMetadata+1))
	if e != nil {
		return BuildLog{}, ErrRemote
	}
	if len(b) > maxMetadata {
		return BuildLog{Text: "日志超过 1 MiB，请在 Jenkins 的受控日志入口查看。", Truncated: true}, nil
	}
	return c.redactBuildLog(b), nil
}

func (c *Client) redactBuildLog(b []byte) BuildLog {
	text := strings.ToValidUTF8(string(b), "�")
	for _, secret := range []string{c.token, base64.StdEncoding.EncodeToString([]byte(c.username + ":" + c.token)), url.QueryEscape(c.token)} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	out := BuildLog{Text: text}
	if len(out.Text) > 65536 {
		out.Text = strings.ToValidUTF8(out.Text[:65536], "")
		out.Truncated = true
	}
	return out
}
