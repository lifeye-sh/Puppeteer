package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

func TestProjectWindowsEnvironmentPackage(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, consumer, asset, env, _, _, _ := windowsPlanFixture(t, srv, owner, false)
	ctx := context.Background()
	base := "/api/projects/" + p
	ci := componentInput()
	ci["slug"] = "runtime"
	ci["runtime"] = "python"
	c := postID(t, srv, base+"/components", ci, owner)
	ui := unitInput(c, env)
	ui["slug"] = "runtime"
	ui["mode"] = "windows-service"
	ui["targetOS"] = "windows"
	u := postID(t, srv, base+"/units", ui, owner)
	unitPath := base + "/units/" + u
	input := projectrelease.RuntimeTemplateInput{ID: "windows-windows-service-python-environment", Revision: 1, UnitVersion: 1, Directory: `C:\apps\runtime`, Entry: "python.exe", RuntimeConsumerUnit: consumer, RuntimeConsumerName: "orders"}
	r := call(t, srv.URL, "POST", unitPath+"/runtime-templates/preview", input, owner, origin)
	expect(t, r, 200)
	var preview projectrelease.RuntimeTemplatePreview
	decodeTest(t, r.body, &preview)
	expect(t, call(t, srv.URL, "PUT", unitPath+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: preview.Config}, owner, origin), 422)
	r = call(t, srv.URL, "POST", unitPath+"/runtime-templates/versions", projectrelease.TemplateVersionInput{Input: input, ReviewedSHA256: preview.SHA256}, owner, origin)
	expect(t, r, 200)
	var version projectrelease.TemplateVersion
	decodeTest(t, r.body, &version)
	preview.Config.ReviewedTemplate = &version.TemplateVersionRef
	expect(t, call(t, srv.URL, "PUT", unitPath+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: preview.Config}, owner, origin), 204)

	data := windowsLanguageTestArtifact(t, "python.exe", "")
	var err error
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	r = uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "1", TargetOS: "windows", TargetArch: "amd64", SHA256: digest}, data)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", unitPath+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: digest, Version: 2}, owner, origin), 204)
	postID(t, srv, unitPath+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "runtime", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: digest}}}, owner, origin)
	expect(t, r, 200)
	v := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "prepare-runtime", UnitID: u, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	assertRolloutListEligibility(t, srv, owner, p, plan["id"].(string), false)
	agent := enrolledProbeAgent(t, srv, owner)
	scope := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: p, UnitID: u, TargetID: asset, RunnerID: agent.AgentID}, Name: "runtime", PublicationRoot: input.Directory, Account: "LocalService", NativeExecutable: input.Entry, NativeWorkingDirectory: `C:\Windows\System32`, RuntimeConsumerUnit: consumer, RuntimeConsumerName: "orders", Binding: projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: p, UnitID: u}, ReaderSID: "S-1-5-80-1-2-3-4-5"}}
	target := projectrelease.WindowsPlanTarget{RunnerID: agent.AgentID, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, Scope: scope}
	store := a.windowsRunStore(httptest.NewRequest("POST", "https://localhost/", nil))
	var actor string
	if err = pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, p).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	in := projectrelease.ServiceRunInput{AssetID: asset, SnapshotSHA256: plan["snapshotSha256"].(string), IdempotencyKey: uuid.NewString()}
	start := func() (projectrelease.WindowsDispatch, error) {
		return store.StartWindows(ctx, actor, p, plan["id"].(string), in, target, auth, a.config.VaultKey)
	}
	target.ExecutionAllowed = true
	if _, err = start(); err == nil {
		t.Fatal("accepted service-enabled preparation")
	}
	target.ExecutionAllowed = false
	d, err := start()
	if err != nil {
		t.Fatal(err)
	}
	scopeSHA, _ := scope.Digest()
	ready := projectwindowsjob.PreparedReceipt{Binding: d.Request.Files.Binding, ScopeSHA256: scopeSHA, RequestSHA256: d.Request.Query().RequestSHA256, State: "ready", ConfigSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64), StartedAt: d.Request.Files.IssuedAt, FinishedAt: time.Now().UTC()}
	if _, err = ready.Execution(d.Request, scope); err == nil {
		t.Fatal("prepared receipt authorized execution")
	}
	raw, _ := json.Marshal(ready)
	err = store.WithWindowsRun(ctx, actor, p, d.Run.ID, false, auth, func(c context.Context, locked projectrelease.WindowsRun) error {
		return store.FinishWindowsEnvironment(c, locked, d.Request, raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	r = call(t, srv.URL, "GET", base+"/plans/"+plan["id"].(string)+"/windows-runs", nil, owner, origin)
	expect(t, r, 200)
	item := object(t, r)["items"].([]any)[0].(map[string]any)
	want := input.Directory + `\unit-` + u + `\release-` + d.Request.Files.Binding.RequestID + `\payload\python.exe`
	if item["preparedExecutable"] != want || item["state"] != "succeeded" || item["executionPrepared"] != false {
		t.Fatal(item)
	}
	in.IdempotencyKey = uuid.NewString()
	d2, err := start()
	if err != nil || d2.Request.Files.ExpectedRevision != 0 || d2.Request.Files.Binding.LeaseEpoch != 2 {
		t.Fatal("retry allocated a service execution", err)
	}
}

func windowsLanguageTestArtifact(t *testing.T, executable, entry string) []byte {
	t.Helper()
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	file, err := archive.Create(executable)
	if err != nil {
		t.Fatal(err)
	}
	stub := make([]byte, 128)
	copy(stub, "MZ")
	binary.LittleEndian.PutUint32(stub[0x3c:], 128)
	if _, err = file.Write(append(stub, []byte("PE\x00\x00")...)); err != nil {
		t.Fatal(err)
	}
	if err = binary.Write(file, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, NumberOfSections: 1, SizeOfOptionalHeader: 240, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}); err != nil {
		t.Fatal(err)
	}
	if err = binary.Write(file, binary.LittleEndian, pe.OptionalHeader64{Magic: 0x20b, AddressOfEntryPoint: 1, Subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_CUI, NumberOfRvaAndSizes: 16}); err != nil {
		t.Fatal(err)
	}
	if err = binary.Write(file, binary.LittleEndian, pe.SectionHeader32{Name: [8]byte{'.', 't', 'e', 'x', 't'}}); err != nil {
		t.Fatal(err)
	}
	if entry != "" && entry != executable {
		script, e := archive.Create(entry)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = script.Write([]byte("template acceptance fixture")); e != nil {
			t.Fatal(e)
		}
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
