package application

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectArtifactRetention(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug":"artifact-retention","name":"retention"}, owner)
	base := "/api/projects/" + p
	component := postID(t, srv, base+"/components", componentInput(), owner)
	data := projectZIP(t, "app")
	upload := func(version, os string) string {
		r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{
			ComponentID: component, Version: version, TargetOS: os, TargetArch:"amd64", SHA256:fmt.Sprintf("%x",sha256.Sum256(data)),
		},data)
		expect(t,r,200)
		return object(t,r)["id"].(string)
	}
	first := upload("v1","linux")
	second := upload("v2","linux")
	other := upload("v1","windows")
	version := memberVersion(t,srv,owner,p).(float64)
	set := func(v int64, keep int, code int) {
		expect(t,call(t,srv.URL,"PUT",base+"/artifact-retention",map[string]any{"version":v,"keepCount":keep},owner,origin),code)
	}
	set(int64(version)-1,1,409)
	set(int64(version),-1,422)
	set(int64(version),1,204)
	third := upload("v3","linux")
	check := func(id string, present bool) {
		t.Helper()
		var found bool
		if err:=pool.QueryRow(context.Background(),"SELECT EXISTS(SELECT 1 FROM release_artifacts WHERE id=$1)",id).Scan(&found); err!=nil || found!=present { t.Fatalf("artifact %s present=%v err=%v",id,found,err) }
	}
	check(first,false)
	check(second,false)
	check(third,true)
	check(other,true)
	// An immutable version may be needed to roll back a historical release.
	postID(t,srv,base+"/versions",projectrelease.ReleaseVersionInput{Name:"fixed",Items:[]projectrelease.VersionArtifactInput{{ArtifactID:third,SHA256:fmt.Sprintf("%x",sha256.Sum256(data))}}},owner)
	fourth:=upload("v4","linux")
	check(third,true)
	check(fourth,true)
	set(int64(memberVersion(t,srv,owner,p).(float64)),0,204)
	upload("v5","linux")
	check(fourth,true)
}
