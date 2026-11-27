package application

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

func bindingRequest(t *testing.T, server, path string, raw []byte, contentType, bearer string, cookie *http.Cookie) result {
	t.Helper()
	req, e := http.NewRequest("POST", server+path, bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", contentType)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		req.AddCookie(cookie)
		req.Header.Set("Origin", origin)
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	body, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	return result{status: res.StatusCode, body: body}
}

func validTaskArchive(t *testing.T, d projecttaskoutput.Poll, run string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	now := time.Now().UTC()
	exit := 0
	r := projecttaskoutput.Receipt{Format: "nt-local-task-result-v1", Source: "local-process", PlanID: d.PlanID, SnapshotSHA256: d.SnapshotSHA256, DefinitionSHA256: d.DefinitionSHA256, RunID: run, StartedAt: now, FinishedAt: now, Status: "succeeded", ExitCode: &exit, Collection: "complete", Files: []projecttaskoutput.File{}}
	raw, _ := json.Marshal(r)
	for _, name := range []string{"stdout.log", "stderr.log", "receipt.json"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "receipt.json" {
			if _, err = w.Write(raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProjectTaskBindingDispatchAndArchive(t *testing.T) {
	cfg := localReportRuntime()
	cfg.TaskResult.RequiredFiles = nil
	cfg.TaskSchedule = &projectrelease.TaskScheduleConfig{Owner: "platform", Cron: "* * * * *", Timezone: "UTC", Misfire: "fire_once", Overlap: "skip"}
	f := freezeTaskPlan(t, cfg)
	plan := f.plan["id"].(string)
	snap := f.plan["snapshotSha256"].(string)
	asset := f.plan["snapshot"].(map[string]any)["targets"].([]any)[0].(map[string]any)["assetId"].(string)
	path := f.plans + plan + "/task-bindings"
	packetResp := call(t, f.srv.URL, "POST", path, map[string]string{"snapshotSha256": snap, "assetId": asset}, f.owner, origin)
	if packetResp.status != 200 {
		t.Fatalf("binding create: HTTP %d %s", packetResp.status, packetResp.body)
	}
	var packet projecttaskoutput.BindingPacket
	if err := json.Unmarshal(packetResp.body, &packet); err != nil {
		t.Fatal(err)
	}
	service := "/api/project-task-bindings/" + packet.ID
	in := projecttaskoutput.Poll{Mode: "register", PlanID: plan, SnapshotSHA256: snap, DefinitionSHA256: digestTask(packet.Definition)}
	poll := func(t *testing.T, token string, want int) projecttaskoutput.Assignment {
		t.Helper()
		raw, _ := json.Marshal(in)
		r := bindingRequest(t, f.srv.URL, service+"/poll", raw, "application/json", token, nil)
		expect(t, r, want)
		var assignment projecttaskoutput.Assignment
		if want == 200 {
			if err := json.Unmarshal(r.body, &assignment); err != nil {
				t.Fatal(err)
			}
		}
		return assignment
	}
	poll(t, packet.Token, 200)
	poll(t, digestTask([]byte("other")), 403)
	in.Mode = "tick"
	if got := poll(t, packet.Token, 200); got.Action != "idle" {
		t.Fatal(got)
	}
	makeDue := func() {
		t.Helper()
		if _, err := f.pool.Exec(t.Context(), `UPDATE release_task_bindings SET next_at=clock_timestamp()-interval '5 minutes' WHERE id=$1`, packet.ID); err != nil {
			t.Fatal(err)
		}
	}
	makeDue()
	first := poll(t, packet.Token, 200)
	if first.Action != "run" {
		t.Fatal(first)
	}
	makeDue()
	again := poll(t, packet.Token, 200)
	if again.Action != "upload" || again.RunID != first.RunID {
		t.Fatal(again)
	}
	var overlaps int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM release_task_occurrences WHERE binding_id=$1 AND state='overlap'`, packet.ID).Scan(&overlaps); err != nil || overlaps != 1 {
		t.Fatal(overlaps, err)
	}
	data := validTaskArchive(t, in, first.RunID)
	altered := bytes.Replace(data, []byte("stdout.log"), []byte("logold.txt"), 1)
	expect(t, bindingRequest(t, f.srv.URL, service+"/result", altered, "application/zip", packet.Token, nil), 422)
	for range 2 {
		expect(t, bindingRequest(t, f.srv.URL, service+"/result", data, "application/zip", packet.Token, nil), 204)
	}
	archives := f.plans + plan + "/task-archives"
	list := call(t, f.srv.URL, "GET", archives, nil, f.owner, origin)
	expect(t, list, 200)
	var items []taskArchiveSummary
	if err := json.Unmarshal(list.body, &items); err != nil || len(items) != 1 || items[0].BindingID != packet.ID || items[0].SHA256 != digestTask(data) {
		t.Fatal("bound archive list differs", err)
	}
	streams := call(t, f.srv.URL, "GET", archives+"/"+first.RunID+"/streams", nil, f.owner, origin)
	expect(t, streams, 200)
	if object(t, streams)["stdout"] != "" || object(t, streams)["stderr"] != "" {
		t.Fatal("invalid stream view")
	}
	downloaded := call(t, f.srv.URL, "GET", archives+"/"+first.RunID, nil, f.owner, origin)
	expect(t, downloaded, 200)
	if !bytes.Equal(downloaded.body, data) {
		t.Fatal("archive download differs")
	}
	operator := validTaskArchive(t, in, uuid.NewString())
	for range 2 {
		expect(t, bindingRequest(t, f.srv.URL, archives, operator, "application/zip", "", f.owner), 200)
	}
	expect(t, bindingRequest(t, f.srv.URL, archives, data, "application/zip", "", f.owner), 409)
	expect(t, bindingRequest(t, f.srv.URL, archives, []byte("bad zip"), "application/zip", "", f.owner), 422)
	requestKey := uuid.NewString()
	for range 2 {
		expect(t, call(t, f.srv.URL, "POST", path+"/"+packet.ID+"/run", map[string]string{"requestId": requestKey}, f.owner, origin), 204)
	}
	second := poll(t, packet.Token, 200)
	if second.Action != "run" || second.RunID == first.RunID {
		t.Fatal(second)
	}
	expect(t, call(t, f.srv.URL, "DELETE", path+"/"+packet.ID, nil, f.owner, origin), 204)
	poll(t, packet.Token, 403)
	expect(t, call(t, f.srv.URL, "POST", path+"/"+packet.ID+"/resolve", map[string]string{"runId": second.RunID}, f.owner, origin), 204)
	expect(t, call(t, f.srv.URL, "DELETE", path+"/"+packet.ID, nil, f.owner, origin), 204)
}
