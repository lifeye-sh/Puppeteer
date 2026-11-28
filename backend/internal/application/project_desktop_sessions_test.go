package application

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/projectrelease"
)

func createWindowsFilesPlan(t *testing.T, server *httptest.Server, owner *http.Cookie, project, asset, environment string, original map[string]any) (string, *projectrelease.RuntimeConfig, map[string]any) {
	t.Helper()
	base := "/api/projects/" + project
	snapshot := original["snapshot"].(map[string]any)
	artifact := snapshot["artifact"].(map[string]any)
	input := unitInput(artifact["componentId"].(string), environment)
	input["slug"], input["mode"], input["targetOS"] = "installer", "files", "windows"
	unit := postID(t, server, base+"/units", input, owner)
	path := base + "/units/" + unit
	runtime := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{Directory: `C:\packages\fixture`, RetainVersions: 2}}
	expect(t, call(t, server.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: runtime}, owner, origin), 204)
	expect(t, call(t, server.URL, "PUT", path+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact["artifactId"].(string), SHA256: artifact["sha256"].(string), Version: 2}, owner, origin), 204)
	postID(t, server, path+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	r := call(t, server.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "installer-plan", UnitID: unit, ReleaseVersionID: snapshot["releaseVersionId"].(string), ManifestSHA256: snapshot["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, r, 200)
	return unit, runtime, object(t, r)
}

func TestProjectDesktopSession(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, app, server := r02Server(t, false)
	owner := loginAs(t, server, "accept-admin")
	project, _, asset, env, _, original, _ := windowsPlanFixture(t, server, owner, false)
	unit, _, plan := createWindowsFilesPlan(t, server, owner, project, asset, env, original)
	planID := plan["id"].(string)
	base := "/api/projects/" + project + "/plans/" + planID + "/desktop-session"
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(der)
	enroll := desktopEnrollment{desktopIdentity: desktopIdentity{SID: "S-1-5-21-1700-2300-3400-1000", SessionID: 1, KeySHA256: hex.EncodeToString(digest[:]), ExecutableSHA256: strings.Repeat("a", 64)}, AssetID: asset, PublicKey: der}
	issue := func(in desktopEnrollment, want int) desktopChallenge {
		t.Helper()
		r := call(t, server.URL, "POST", base+"/challenges", in, owner, origin)
		expect(t, r, want)
		var c desktopChallenge
		if want == 200 {
			if err := json.Unmarshal(r.body, &c); err != nil {
				t.Fatal(err)
			}
			if c.Format != desktopChallengeFormat || c.AssetID != asset || c.ProjectID != project || c.PlanID != planID || len(c.Nonce) != 64 || c.ExpiresAt.Sub(c.IssuedAt) != 5*time.Minute {
				t.Fatal("incorrect challenge")
			}
		}
		return c
	}
	sign := func(c desktopChallenge, state string, at time.Time) desktopEvidence {
		t.Helper()
		c.Format = desktopObservationFormat
		payload, err := json.Marshal(desktopObservation{desktopChallenge: c, ObservedAt: at, State: state})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(payload)
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		return desktopEvidence{Payload: payload, Signature: sig}
	}
	submit := func(e desktopEvidence, want int) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", base+"/observations", e, owner, origin), want)
	}
	bad := enroll
	bad.KeySHA256 = strings.Repeat("0", 64)
	issue(bad, 422)
	bad = enroll
	bad.AssetID = uuid.NewString()
	issue(bad, 422)
	expect(t, call(t, server.URL, "POST", base+"/challenges", enroll, nil, origin), 401)
	expect(t, call(t, server.URL, "POST", base+"/challenges", enroll, owner, "https://foreign.invalid"), 403)
	role := postID(t, server, "/api/admin/roles", map[string]any{"name": "desktop reader", "permissions": []string{"project.manage"}}, owner)
	viewerID := postID(t, server, "/api/admin/users", userInput("desktop-viewer", []string{role}, nil), owner)
	viewer := loginAs(t, server, "desktop-viewer")
	expect(t, call(t, server.URL, "GET", base, nil, viewer, origin), 404)
	addProjectMember(t, server, owner, project, "desktop-viewer", "viewer")
	expect(t, call(t, server.URL, "POST", base+"/challenges", enroll, viewer, origin), 403)
	c := issue(enroll, 200)
	at := time.Now().UTC()
	for _, alter := range []func(*desktopChallenge){
		func(x *desktopChallenge) { x.Nonce = strings.Repeat("0", 64) },
		func(x *desktopChallenge) { x.SID = "S-1-5-18" },
		func(x *desktopChallenge) { x.SessionID++ },
		func(x *desktopChallenge) { x.ExecutableSHA256 = strings.Repeat("b", 64) },
		func(x *desktopChallenge) { x.SnapshotSHA256 = strings.Repeat("c", 64) },
		func(x *desktopChallenge) { x.AssetID = uuid.NewString() },
		func(x *desktopChallenge) { x.ProjectID = uuid.NewString() },
		func(x *desktopChallenge) { x.PlanID = uuid.NewString() },
		func(x *desktopChallenge) { x.ExpiresAt = x.ExpiresAt.Add(time.Minute) },
	} {
		other := c
		alter(&other)
		submit(sign(other, "running", at), 409)
	}
	submit(sign(c, "running", c.IssuedAt.Add(-time.Microsecond)), 409)
	submit(sign(c, "running", c.ExpiresAt), 409)
	submit(sign(c, "launch", at), 422)
	signed := sign(c, "running", at)
	expect(t, call(t, server.URL, "POST", base+"/observations", signed, viewer, origin), 409)
	for _, raw := range [][]byte{
		bytes.Replace(signed.Payload, []byte(`"state":`), []byte(`"state":"not_running","state":`), 1),
		bytes.Replace(signed.Payload, []byte(`"state":`), []byte(`"State":`), 1),
	} {
		ambiguous := signed
		ambiguous.Payload = raw
		submit(ambiguous, 422)
	}
	fake := signed
	fake.Signature = bytes.Clone(signed.Signature)
	fake.Signature[0] ^= 1
	submit(fake, 403)
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- call(t, server.URL, "POST", base+"/observations", signed, owner, origin).status }()
	}
	codes := []int{<-results, <-results}
	sort.Ints(codes)
	if codes[0] != 200 || codes[1] != 409 {
		t.Fatalf("concurrent consumption %v", codes)
	}
	list := readTargets(t, server, owner, base)
	items := list["items"].([]any)
	if list["canAuthorize"] != true || len(items) != 1 || items[0].(map[string]any)["state"] != "running" {
		t.Fatal("missing historical observation", list)
	}
	for _, secret := range []string{"nonce", "payload", "signature", "publicKey"} {
		if _, ok := items[0].(map[string]any)[secret]; ok {
			t.Fatal("listed raw evidence", secret)
		}
	}
	second := issue(enroll, 200)
	waiting := sign(second, "not_running", time.Now().UTC())
	act := enroll
	act.Operation = "launch"
	launch := issue(act, 200)
	claim := func(c desktopChallenge, status int) {
		t.Helper()
		expect(t, call(t, server.URL, "POST", base+"/claim", sign(c, "claim", time.Now().UTC()), nil, origin), status)
	}
	submit(sign(launch, "running", time.Now().UTC()), 409)
	badAction := launch
	badAction.Operation = "enable_login"
	claim(badAction, 403)
	fakeClaim := sign(launch, "claim", time.Now().UTC())
	fakeClaim.Signature[0] ^= 1
	expect(t, call(t, server.URL, "POST", base+"/claim", fakeClaim, nil, origin), 403)
	claim(launch, 200)
	claim(launch, 409)
	submit(sign(launch, "waiting_login", time.Now().UTC()), 422)
	submit(sign(launch, "exited", time.Now().UTC()), 200)
	act.Operation = "enable_login"
	loginGrant := issue(act, 200)
	var actor string
	if err := pool.QueryRow(t.Context(), "SELECT owner_id FROM release_projects WHERE id=$1", project).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	policy := authorization.PolicyDocument{Name: "desktop target revoked", Enabled: true, UserIDs: []string{actor}, Actions: map[string]bool{"connect": false}, Timezone: "UTC", Mode: "blacklist"}
	pid := postID(t, server, "/api/admin/policies/strategy", policy, owner)
	claim(loginGrant, 403)
	submit(waiting, 403)
	issue(enroll, 403)
	list = readTargets(t, server, owner, base)
	if list["canAuthorize"] != false || len(list["items"].([]any)) != 0 {
		t.Fatal("revoked asset exposed", list)
	}
	expect(t, call(t, server.URL, "DELETE", "/api/admin/policies/strategy/"+pid+"?version=1", nil, owner, origin), 204)
	claim(loginGrant, 200)
	submit(sign(loginGrant, "waiting_login", time.Now().UTC()), 200)
	submit(waiting, 200)
	expired := issue(enroll, 200)
	if _, err := pool.Exec(t.Context(), `UPDATE release_desktop_challenges SET issued_at=issued_at-interval '6 minutes',expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, expired.ChallengeID); err != nil {
		t.Fatal(err)
	}
	submit(sign(expired, "running", time.Now().UTC()), 409)
	expiredAction := issue(act, 200)
	claim(expiredAction, 200)
	if _, err := pool.Exec(t.Context(), `UPDATE release_desktop_challenges SET issued_at=issued_at-interval '6 minutes',expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, expiredAction.ChallengeID); err != nil {
		t.Fatal(err)
	}
	rowFound := false
	for _, entry := range readTargets(t, server, owner, base)["items"].([]any) {
		row := entry.(map[string]any)
		if row["challengeId"] == expiredAction.ChallengeID {
			rowFound = row["state"] == "unconfirmed"
		}
	}
	if !rowFound {
		t.Fatal("expired claimed action lost its unresolved outcome")
	}
	for range 8 {
		issue(enroll, 200)
	}
	issue(enroll, 409)
	t.Run("review expiration", func(t *testing.T) {
		projectPath := "/api/projects/" + project
		postID(t, server, "/api/admin/grants", map[string]any{"userId": viewerID, "resourceId": asset}, owner)
		policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{viewerID}, "operate": []string{}, "requireApproval": true}
		expect(t, call(t, server.URL, "PUT", projectPath+"/environments/"+env+"/access-policy", map[string]any{"version": 1, "policy": policy}, owner, origin), 200)
		snapshot := original["snapshot"].(map[string]any)
		input := projectrelease.ReleasePlanInput{Name: "reviewed-desktop", UnitID: unit, ReleaseVersionID: snapshot["releaseVersionId"].(string),
			ManifestSHA256: snapshot["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 2}
		created := call(t, server.URL, "POST", projectPath+"/plans", input, owner, origin)
		expect(t, created, 200)
		reviewed := object(t, created)
		path := projectPath + "/plans/" + reviewed["id"].(string)
		digest := reviewed["snapshotSha256"].(string)
		authorize := func(in desktopEnrollment) result {
			return call(t, server.URL, "POST", path+"/desktop-session/challenges", in, owner, origin)
		}
		expect(t, authorize(enroll), 422)
		approval := postID(t, server, path+"/reviews", projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: digest, Reason: "desktop sample"}, owner)
		withReview := enroll
		withReview.ReviewID = approval
		expect(t, authorize(withReview), 409)
		expect(t, call(t, server.URL, "PUT", path+"/reviews/"+approval, projectrelease.ReviewDecision{Version: 1, SnapshotSHA256: digest, Decision: "approved", Note: "checked"}, viewer, origin), 200)
		var expiry time.Time
		if err := pool.QueryRow(t.Context(), `UPDATE release_plan_reviews SET expires_at=clock_timestamp()+interval '1 minute' WHERE id=$1 RETURNING expires_at`, approval).Scan(&expiry); err != nil {
			t.Fatal(err)
		}
		r := authorize(withReview)
		expect(t, r, 200)
		var challenge desktopChallenge
		if err := json.Unmarshal(r.body, &challenge); err != nil || !challenge.ExpiresAt.Equal(expiry) {
			t.Fatal("challenge outlived review", err)
		}
		waiting := sign(challenge, "running", time.Now().UTC())
		if _, err := pool.Exec(t.Context(), `UPDATE release_plan_reviews SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1`, approval); err != nil {
			t.Fatal(err)
		}
		expect(t, call(t, server.URL, "POST", path+"/desktop-session/observations", waiting, owner, origin), 409)
	})
	if err := app.QuarantineRestoredState(t.Context(), "desktop-session-restore", "control-plane"); err != nil {
		t.Fatal(err)
	}
	var completed, pending int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER(WHERE observed_at IS NOT NULL),count(*) FILTER(WHERE observed_at IS NULL) FROM release_desktop_challenges WHERE plan_id=$1`, planID).Scan(&completed, &pending); err != nil || completed != 4 || pending != 0 {
		t.Fatalf("restore observations=%d challenges=%d error=%v", completed, pending, err)
	}
}
