package application

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectDesktopDistributionBatches(t *testing.T) {
	pool, _, server := r02Server(t, false)
	owner := loginAs(t, server, "accept-admin")
	project, _, pilot, env, cred, original, _ := windowsPlanFixture(t, server, owner, false)
	unit, _, _ := createWindowsFilesPlan(t, server, owner, project, pilot, env, original)
	other := postID(t, server, "/api/admin/assets", assetInput("second-desktop", cred, ""), owner)
	base := "/api/projects/" + project
	snapshot := original["snapshot"].(map[string]any)
	postID(t, server, base+"/units/"+unit+"/targets", map[string]any{"assetId": other, "version": 4}, owner)
	planInput := projectrelease.ReleasePlanInput{Name: "desktop-waves", UnitID: unit, ReleaseVersionID: snapshot["releaseVersionId"].(string), ManifestSHA256: snapshot["manifestSha256"].(string), UnitVersion: 5, EnvironmentVersion: 1, ComponentVersion: 1}
	plan := object(t, call(t, server.URL, "POST", base+"/plans", planInput, owner, origin))
	planID := plan["id"].(string)
	basePlan := base + "/plans/" + planID
	type response struct {
		Batch desktopBatch `json:"batch"`
	}
	state := func() desktopBatch {
		t.Helper()
		r := call(t, server.URL, "GET", basePlan+"/desktop-batches", nil, owner, origin)
		expect(t, r, 200)
		var v response
		if e := json.Unmarshal(r.body, &v); e != nil {
			t.Fatal(e)
		}
		return v.Batch
	}
	req := desktopBatchInput{Action: "create", Snapshot: plan["snapshotSha256"].(string), Groups: []desktopGroupInput{{Name: "pilot", Assets: []string{pilot}}, {Name: "all", Assets: []string{other}}}, desktopBatchPolicy: desktopBatchPolicy{Gate: "running", Executable: strings.Repeat("e", 64)}}
	post := func(in desktopBatchInput, want int) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", basePlan+"/desktop-batches", in, owner, origin), want)
	}
	control := func(action, asset string, code int) {
		t.Helper()
		post(desktopBatchInput{Action: action, Version: state().Version, Asset: asset, Snapshot: req.Snapshot}, code)
	}
	invalid := req
	invalid.Groups = []desktopGroupInput{{Name: "missing", Assets: []string{other}}}
	post(invalid, 422)
	post(req, 200)
	key, e := rsa.GenerateKey(rand.Reader, 3072)
	if e != nil {
		t.Fatal(e)
	}
	der, e := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	fingerprint := sha256.Sum256(der)
	enroll := desktopEnrollment{desktopIdentity: desktopIdentity{SID: "S-1-5-21-1111-2222-3333-1000", SessionID: 1, ExecutableSHA256: req.Executable, KeySHA256: hex.EncodeToString(fingerprint[:])}, PublicKey: der}
	issue := func(asset string, want int) desktopChallenge {
		t.Helper()
		enroll.AssetID = asset
		r := call(t, server.URL, "POST", basePlan+"/desktop-session/challenges", enroll, owner, origin)
		expect(t, r, want)
		var c desktopChallenge
		if want == 200 {
			if e := json.Unmarshal(r.body, &c); e != nil {
				t.Fatal(e)
			}
		}
		return c
	}
	proof := func(c desktopChallenge, result string) desktopEvidence {
		t.Helper()
		c.Format = desktopObservationFormat
		raw, e := json.Marshal(desktopObservation{desktopChallenge: c, State: result, ObservedAt: time.Now().UTC()})
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(raw)
		sig, e := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if e != nil {
			t.Fatal(e)
		}
		return desktopEvidence{Payload: raw, Signature: sig}
	}
	report := func(c desktopChallenge, result string) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", basePlan+"/desktop-session/observations", proof(c, result), owner, origin), 200)
	}
	claim := func(c desktopChallenge, want int) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", basePlan+"/desktop-session/claim", proof(c, "claim"), nil, origin), want)
	}
	archive := func(asset string, want int) {
		t.Helper()
		r := call(t, server.URL, "GET", basePlan+"/desktop-batches/archive?assetId="+asset, nil, owner, origin)
		expect(t, r, want)
		if want == 200 {
			sum := sha256.Sum256(r.body)
			if hex.EncodeToString(sum[:]) != state().Artifact {
				t.Fatal("download differs from frozen artifact")
			}
		}
	}
	definition := func(asset string, want int) result {
		t.Helper()
		r := call(t, server.URL, "GET", basePlan+"/windows-installer-definition?assetId="+asset, nil, owner, origin)
		expect(t, r, want)
		return r
	}
	issue(other, 409)
	definition(other, 409)
	archive(other, 409)
	archive(pilot, 200)
	control("advance", "", 409)
	enroll.Operation = "launch"
	obsolete := issue(pilot, 200)
	enroll.Operation = ""
	old := issue(pilot, 200)
	fail := issue(pilot, 200)
	report(fail, "not_running")
	if state().Targets[0].State != "failed" {
		t.Fatal(state())
	}
	control("retry", other, 409)
	control("retry", pilot, 200)
	claim(obsolete, 409)
	report(old, "running")
	if state().Targets[0].State != "pending" || state().Targets[0].Attempt != 2 {
		t.Fatal("old proof crossed retry boundary", state())
	}
	enroll.Operation = "launch"
	current := issue(pilot, 200)
	enroll.Operation = ""
	control("pause", "", 200)
	claim(current, 409)
	archive(pilot, 409)
	definition(pilot, 409)
	issue(pilot, 409)
	control("resume", "", 200)
	claim(current, 200)
	enroll.ExecutableSHA256 = strings.Repeat("d", 64)
	report(issue(pilot, 200), "running")
	control("advance", "", 409)
	enroll.ExecutableSHA256 = req.Executable
	report(issue(pilot, 200), "running")
	control("advance", "", 200)
	archive(other, 200)
	archive(pilot, 409)
	report(issue(other, 200), "running")
	control("advance", "", 200)
	if st := state(); st.State != "completed" || st.Targets[0].Evidence == "" || st.Targets[1].Evidence == "" {
		t.Fatal(st)
	}
	var count int
	if e = pool.QueryRow(context.Background(), "SELECT count(*) FROM release_desktop_batch_receipts WHERE plan_id=$1", planID).Scan(&count); e != nil || count != 3 {
		t.Fatalf("evidence count %d %v", count, e)
	}
	// The second plan uses real installer definition export and journal import.
	planInput.Name = "installer-waves"
	plan = object(t, call(t, server.URL, "POST", base+"/plans", planInput, owner, origin))
	planID = plan["id"].(string)
	basePlan = base + "/plans/" + planID
	req.Snapshot = plan["snapshotSha256"].(string)
	req.desktopBatchPolicy = desktopBatchPolicy{Gate: "installed", Product: "sample", ExpectedVersion: "2.0", Scope: "user"}
	early := definition(pilot, 200)
	post(req, 409)
	hash := sha256.Sum256(early.body)
	if _, e = pool.Exec(context.Background(), "UPDATE release_installer_definitions SET expires_at=clock_timestamp()-interval '1 second' WHERE digest=$1", hex.EncodeToString(hash[:])); e != nil {
		t.Fatal(e)
	}
	post(req, 200)
	r := definition(pilot, 200)
	var d windowsInstallerDefinition
	if e = json.Unmarshal(r.body, &d); e != nil {
		t.Fatal(e)
	}
	hash = sha256.Sum256(r.body)
	observed := "2.0.0.0"
	j := installerJournal{PlanID: planID, AssetID: pilot, Snapshot: d.SnapshotSHA256, Definition: hex.EncodeToString(hash[:]), Policy: strings.Repeat("b", 64), Artifact: d.ArtifactSHA256, Product: "sample", Scope: "user", Action: "install", Expected: observed, Boot: "638900000000000000", State: "manual_required", UpdatedAt: time.Now().UTC()}
	imp := func(j installerJournal) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", basePlan+"/windows-installer-observations", j, owner, origin), 200)
	}
	imp(j)
	control("advance", "", 409)
	j.State = "manual_verified"
	j.Detected = &observed
	j.UpdatedAt = j.UpdatedAt.Add(time.Millisecond)
	imp(j)
	control("advance", "", 200)
	if state().Current != 2 {
		t.Fatal("missing confirmed installer advancement")
	}
}
