package projectsource

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const buildTestID = "12345678-1234-4234-8234-123456789abc"

func TestJenkinsBuildCorrelationAndRecovery(t *testing.T) {
	var base string
	var posts atomic.Int32
	var queueGone, wrongRequest, wrongQueue, wrongURL atomic.Bool
	actions := func() []any {
		value := buildTestID
		if wrongRequest.Load() {
			value = "foreign"
		}
		return []any{map[string]any{"parameters": []any{map[string]any{"name": RequestParameter, "value": value}}}}
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "builder" || p != "private-build-token" {
			t.Error("credential binding")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/crumbIssuer/api/json":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "bound", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]string{"crumbRequestField": "Jenkins-Crumb", "crumb": "one"})
		case "/job/team/job/app/buildWithParameters":
			cookie, e := r.Cookie("session")
			if r.Method != "POST" || r.Header.Get("Jenkins-Crumb") != "one" || e != nil || cookie.Value != "bound" || r.FormValue(RequestParameter) != buildTestID {
				t.Error("unsafe submission")
				w.WriteHeader(400)
				return
			}
			posts.Add(1)
			w.Header().Set("Location", base+"/queue/item/41/")
			w.WriteHeader(201)
		case "/job/team/job/app/api/json":
			if r.URL.Query().Get("tree") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"builds": []any{map[string]any{"number": 7, "queueId": 41, "actions": actions()}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"_class": "hudson.model.FreeStyleProject", "buildable": true, "url": base + "/job/team/job/app/", "property": []any{map[string]any{"parameterDefinitions": []any{map[string]string{"name": RequestParameter, "type": "StringParameterDefinition"}}}}})
		case "/queue/item/41/api/json", "/queue/api/json":
			if queueGone.Load() {
				if r.URL.Path == "/queue/api/json" {
					fmt.Fprint(w, `{"items":[]}`)
				} else {
					w.WriteHeader(404)
				}
				return
			}
			q := map[string]any{"id": 41, "task": map[string]string{"url": base + "/job/team/job/app/"}, "actions": actions()}
			if r.URL.Path == "/queue/api/json" {
				_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{q}})
			} else {
				_ = json.NewEncoder(w).Encode(q)
			}
		case "/job/team/job/app/7/api/json":
			queue := 41
			if wrongQueue.Load() {
				queue = 42
			}
			uri := base + "/job/team/job/app/7/"
			if wrongURL.Load() {
				uri = base + "/job/foreign/7/"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 7, "queueId": queue, "building": false, "result": "SUCCESS", "url": uri, "actions": actions()})
		case "/job/team/job/app/7/consoleText":
			fmt.Fprint(w, "token=private-build-token\nok\x1b")
		default:
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	base = fixture.URL
	c, e := NewJenkins(base, "builder", "private-build-token", true)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx := context.Background()
	if e = c.CheckBuildJob(ctx, "team/app"); e != nil {
		t.Fatal(e)
	}
	id, e := c.StartBuild(ctx, "team/app", buildTestID)
	if e != nil || id != 41 || posts.Load() != 1 {
		t.Fatal(id, e)
	}
	v, e := c.ObserveBuild(ctx, "team/app", buildTestID, 0, 0)
	if e != nil || v.State != "queued" || v.QueueID != 41 {
		t.Fatal(v, e)
	}
	queueGone.Store(true)
	for _, q := range []int64{0, 41} {
		v, e = c.ObserveBuild(ctx, "team/app", buildTestID, q, 0)
		if e != nil || v.State != "succeeded" || v.Number != 7 {
			t.Fatal(v, e)
		}
	}
	log, e := c.BuildLog(ctx, "team/app", buildTestID, 41, 7)
	if e != nil || strings.Contains(log.Text, "private-build-token") || !strings.Contains(log.Text, "[REDACTED]") || strings.Contains(log.Text, "\x1b") {
		t.Fatal("log redaction", e)
	}
	for _, flag := range []*atomic.Bool{&wrongRequest, &wrongQueue, &wrongURL} {
		flag.Store(true)
		if _, e = c.ObserveBuild(ctx, "team/app", buildTestID, 41, 7); e == nil {
			t.Fatal("foreign build accepted")
		}
		flag.Store(false)
	}
	if posts.Load() != 1 {
		t.Fatal("readonly lookup repeated POST")
	}
}
func TestJenkinsBuildRejectsRedirectAndMissingParameter(t *testing.T) {
	var posts atomic.Int32
	var base string
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/crumbIssuer/api/json":
			w.WriteHeader(404)
		case "/job/app/api/json":
			fmt.Fprintf(w, `{"_class":"hudson.model.FreeStyleProject","buildable":true,"url":%q,"property":[]}`, base+"/job/app/")
		case "/job/app/buildWithParameters":
			posts.Add(1)
			w.Header().Set("Location", "https://example.test/queue/item/1/")
			w.WriteHeader(201)
		default:
			t.Error("unexpected request")
			w.WriteHeader(500)
		}
	}))
	defer fixture.Close()
	base = fixture.URL
	c, e := NewJenkins(base, "builder", "secret", true)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = c.CheckBuildJob(context.Background(), "app"); e == nil {
		t.Fatal("unbound job accepted")
	}
	if _, e = c.StartBuild(context.Background(), "app", buildTestID); e == nil {
		t.Fatal("foreign queue location accepted")
	}
	if posts.Load() != 1 {
		t.Fatal("submission replayed")
	}
	if _, e = c.StartBuild(context.Background(), "../app", buildTestID); e == nil || posts.Load() != 1 {
		t.Fatal("invalid job submitted")
	}
}
