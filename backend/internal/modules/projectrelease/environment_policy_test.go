package projectrelease

import "testing"

func TestEnvironmentActionPolicy(t *testing.T) {
	id := "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa"
	env := Environment{EnvironmentInput: EnvironmentInput{Tier: "production"}}
	for _, role := range []string{"owner", "maintainer", "viewer"} {
		for _, action := range []string{"configure", "deploy", "approve", "operate", "unknown"} {
			want := action != "unknown" && (role == "owner" || role == "maintainer" && action == "configure")
			if got := environmentAllowed(Project{AccessRole: role}, env, id, action); got != want {
				t.Fatalf("%s/%s=%v", role, action, got)
			}
		}
	}
	env.Policy = &EnvironmentPolicy{Configure: []string{id}, Deploy: []string{id}, Approve: []string{id}, Operate: []string{id}}
	for _, role := range []string{"maintainer", "viewer"} {
		for _, action := range []string{"configure", "deploy", "approve", "operate"} {
			want := role == "maintainer" || action == "approve"
			if got := environmentAllowed(Project{AccessRole: role}, env, id, action); got != want {
				t.Fatalf("%s/%s=%v", role, action, got)
			}
			if environmentAllowed(Project{AccessRole: role, Archived: true}, env, id, action) {
				t.Fatal("archived authorized")
			}
			if environmentAllowed(Project{AccessRole: role}, env, "bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb", action) {
				t.Fatal("unlisted authorized")
			}
		}
	}
	if !approvalRequired(env) {
		t.Fatal("production approval disabled")
	}
	env.Tier = "test"
	if approvalRequired(env) {
		t.Fatal("unexpected approval")
	}
	env.Policy.RequireApproval = true
	if !approvalRequired(env) {
		t.Fatal("explicit approval ignored")
	}
}
