package application

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestProjectReleaseOwnershipConcurrencyAndAudit(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "project-owner", "permissions": []string{"project.manage"}}, admin)
	postID(t, srv, "/api/admin/users", userInput("project-alice", []string{role}, nil), admin)
	postID(t, srv, "/api/admin/users", userInput("project-bob", []string{role}, nil), admin)
	postID(t, srv, "/api/admin/users", userInput("project-denied", nil, nil), admin)
	alice := loginAs(t, srv, "project-alice")
	bob := loginAs(t, srv, "project-bob")
	denied := loginAs(t, srv, "project-denied")
	body := map[string]any{"slug": "orders", "name": "订单", "description": "PRIVATE_PROJECT_MARKER"}
	expect(t, call(t, srv.URL, "GET", "/api/projects", nil, nil, origin), 401)
	expect(t, call(t, srv.URL, "GET", "/api/projects", nil, denied, origin), 403)
	expect(t, call(t, srv.URL, "POST", "/api/projects", body, denied, origin), 403)
	expect(t, call(t, srv.URL, "POST", "/api/projects", body, alice, "https://foreign.invalid"), 403)
	id := postID(t, srv, "/api/projects", body, alice)
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+id+"/archive", map[string]any{"version": 1}, alice, origin), 422)
	expect(t, call(t, srv.URL, "POST", "/api/projects", map[string]any{"slug": "forged", "name": "forged", "ownerId": "00000000-0000-0000-0000-000000000000"}, alice, origin), 400)
	expect(t, call(t, srv.URL, "POST", "/api/projects", body, alice, origin), 409)
	// Identical slug is valid for another owner, but does not grant access to Alice's project.
	postID(t, srv, "/api/projects", body, bob)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+id, nil, bob, origin), 404)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+id, nil, admin, origin), 404)
	list := call(t, srv.URL, "GET", "/api/projects?status=all", nil, bob, origin)
	expect(t, list, 200)
	if strings.Contains(string(list.body), id) {
		t.Fatal("cross-owner list leak")
	}
	body["version"] = 1
	expect(t, call(t, srv.URL, "PUT", "/api/projects/"+id, body, bob, origin), 404)
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+id+"/archive", map[string]any{"version": 1, "archived": true}, bob, origin), 404)
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses <- call(t, srv.URL, "PUT", "/api/projects/"+id, body, alice, origin).status
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal("lost update", counts)
	}
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+id+"/archive", map[string]any{"version": 1, "archived": true}, alice, origin), 409)
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+id+"/archive", map[string]any{"version": 2, "archived": true}, alice, origin), 200)
	body["version"] = 3
	expect(t, call(t, srv.URL, "PUT", "/api/projects/"+id, body, alice, origin), 409)
	active := object(t, call(t, srv.URL, "GET", "/api/projects", nil, alice, origin))
	archived := object(t, call(t, srv.URL, "GET", "/api/projects?status=archived", nil, alice, origin))
	if active["total"].(float64) != 0 || archived["total"].(float64) != 1 {
		t.Fatal("archive filter", active, archived)
	}
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+id+"/archive", map[string]any{"version": 3, "archived": false}, alice, origin), 200)
	for _, path := range []string{"/api/projects?page=0", "/api/projects?status=invalid", "/api/projects/not-an-id"} {
		expect(t, call(t, srv.URL, "GET", path, nil, alice, origin), 422)
	}
	var leaked, events int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE details::text LIKE '%PRIVATE_PROJECT_MARKER%'),count(*) FROM operation_logs WHERE action LIKE 'project.%'`).Scan(&leaked, &events); err != nil || leaked != 0 || events != 5 {
		t.Fatal("audit isolation", leaked, events, err)
	}
	expect(t, call(t, srv.URL, "PUT", "/api/admin/roles/"+role, map[string]any{"name": "project-owner", "version": 1, "permissions": []string{}}, admin, origin), 200)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+id, nil, alice, origin), 403)
}

func TestProjectReleasePaginationAndCapabilities(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	account := object(t, call(t, srv.URL, "GET", "/api/account/info", nil, admin, origin))
	for i := 0; i < 35; i++ {
		if _, err := pool.Exec(context.Background(), `INSERT INTO release_projects(owner_id,slug,name) VALUES($1,$2,$3)`, account["id"], fmt.Sprintf("project-%02d", i), fmt.Sprintf("示例-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	first := object(t, call(t, srv.URL, "GET", "/api/projects", nil, admin, origin))
	second := object(t, call(t, srv.URL, "GET", "/api/projects?page=2", nil, admin, origin))
	if first["total"].(float64) != 35 || len(first["items"].([]any)) != 30 || len(second["items"].([]any)) != 5 {
		t.Fatal(first, second)
	}
	found := object(t, call(t, srv.URL, "GET", "/api/projects?search=PROJECT-01", nil, admin, origin))
	if found["total"].(float64) != 1 {
		t.Fatal(found)
	}
	features := object(t, call(t, srv.URL, "GET", "/api/system/capabilities", nil, admin, origin))["features"].(map[string]any)
	if features["projects.manage"].(map[string]any)["state"] != "available" || features["projects.deploy"].(map[string]any)["state"] != "not_implemented" {
		t.Fatal("incorrect capability advertisement", features)
	}
}
