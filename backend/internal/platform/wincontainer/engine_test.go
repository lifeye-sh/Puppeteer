package wincontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

func TestWindowsBuildMatrix(t *testing.T) {
	for _, c := range []struct {
		host, image int
		server      bool
		isolation   string
		ok          bool
	}{
		{17763, 17763, true, "process", true}, {17763, 20348, true, "hyperv", false}, {20348, 17763, true, "process", false}, {20348, 17763, true, "hyperv", true}, {26100, 20348, true, "process", true}, {22631, 20348, false, "process", true}, {22631, 26100, false, "hyperv", false}, {22631, 17763, false, "process", false}, {22631, 17763, false, "hyperv", true}, {14393, 14393, true, "process", false}, {26100, 26100, false, "process", true},
	} {
		if got := Compatible(Host{Build: c.host, Server: c.server}, fmt.Sprintf("10.0.%d.324", c.image), c.isolation); got != c.ok {
			t.Errorf("%+v => %v", c, got)
		}
	}
}
func fixtureMessage() Message {
	m := Message{Type: Stream, QueryID: uuid.NewString(), RunID: uuid.NewString(), AgentID: uuid.NewString(), AssetID: uuid.NewString(), PlanID: uuid.NewString(), Epoch: 1, Deadline: time.Now().Add(time.Minute), Action: "deploy", Snapshot: strings.Repeat("a", 64), Scope: Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Repository: "example.test/catalog/app"}, Manifest: Manifest{Format: "nt-windows-container-v1", Image: "example.test/catalog/app@sha256:" + strings.Repeat("d", 64), Isolation: "process"}}
	m.Candidate = m.RunID
	m.CandidateSnapshot = m.Snapshot
	return m
}

type fixtureEngine struct {
	rows                    map[string]*inspected
	incompatible, unhealthy bool
	next                    int
	mutations               int
	image                   string
}

func (f *fixtureEngine) EngineCommand(_ context.Context, a ...string) ([]byte, error) {
	switch {
	case a[0] == "version":
		return []byte(`{"Os":"windows","Arch":"amd64"}`), nil
	case a[0] == "image":
		v := "10.0.20348.1"
		if f.incompatible {
			v = "10.0.26100.100"
		}
		return json.Marshal([]map[string]any{{"Os": "windows", "Architecture": "amd64", "OsVersion": v, "RepoDigests": []string{a[2]}, "Config": map[string]any{"Healthcheck": map[string]any{"Test": []string{"CMD", "health.exe"}}}}})
	case a[0] == "container" && a[1] == "ls":
		var ids []string
		for id, r := range f.rows {
			for _, s := range a {
				if s == "name=^/"+r.Name+"$" || r.State.Running && s == "label="+owner+"unit="+r.Config.Labels[owner+"unit"] {
					ids = append(ids, id)
				}
			}
		}
		return []byte(strings.Join(ids, "\n")), nil
	case a[0] == "container" && a[1] == "inspect":
		return json.Marshal([]*inspected{f.rows[a[2]]})
	case a[0] == "container" && a[1] == "create":
		f.next++
		r := &inspected{ID: fmt.Sprintf("%064x", f.next)}
		r.Config.Labels = map[string]string{}
		r.Config.Image = a[len(a)-1]
		for i, s := range a {
			if s == "--name" {
				r.Name = a[i+1]
			}
			if s == "--label" {
				k, v, _ := strings.Cut(a[i+1], "=")
				r.Config.Labels[k] = v
			}
		}
		f.rows[r.ID] = r
		f.mutations++
		return []byte(r.ID), nil
	case a[0] == "container":
		id := a[len(a)-1]
		r := f.rows[id]
		if r == nil {
			return nil, ErrInvalid
		}
		f.mutations++
		switch a[1] {
		case "start":
			r.State.Running = true
			r.State.Health = &struct{ Status string }{Status: "healthy"}
			if f.unhealthy && r.Config.Image == f.image {
				r.State.Health.Status = "unhealthy"
			}
		case "stop":
			r.State.Running = false
		case "rm":
			delete(f.rows, id)
		default:
			return nil, ErrInvalid
		}
		return nil, nil
	}
	return nil, ErrInvalid
}
func TestCandidateRecoveryAndRollback(t *testing.T) {
	ctx := context.Background()
	h := Host{Build: 20348, Server: true}
	f := &fixtureEngine{rows: map[string]*inspected{}}
	first := fixtureMessage()
	check := first
	check.Action = "check"
	hyper := check
	hyper.Manifest.Isolation = "hyperv"
	if result := Execute(ctx, f, h, hyper); result.Reason != "isolation_unavailable" || !result.Valid(hyper) || f.mutations != 0 {
		t.Fatal("missing Hyper-V host services", result)
	}
	if r := Execute(ctx, f, h, check); !r.Valid(check) || r.Reason != "compatible" || f.mutations != 0 {
		t.Fatal(r)
	}
	f.incompatible = true
	if r := Execute(ctx, f, h, first); r.Reason != "incompatible" || f.mutations != 0 {
		t.Fatal(r)
	}
	f.incompatible = false
	if r := Execute(ctx, f, h, first); !r.Valid(first) || r.Reason != "healthy" {
		t.Fatal(r)
	}
	n := f.mutations
	if r := Execute(ctx, f, h, first); r.Reason != "healthy" || f.mutations != n {
		t.Fatal("duplicate", r)
	}
	second := first
	second.QueryID, second.RunID, second.Previous = uuid.NewString(), uuid.NewString(), first.Candidate
	second.Candidate = second.RunID
	second.Manifest.Image = "example.test/catalog/app@sha256:" + strings.Repeat("c", 64)
	second.Snapshot = strings.Repeat("b", 64)
	second.CandidateSnapshot = second.Snapshot
	f.unhealthy = true
	f.image = second.Manifest.Image
	if r := Execute(ctx, f, h, second); !r.Valid(second) || r.Reason != "restored" || len(f.rows) != 1 {
		t.Fatal(r)
	}
	f.unhealthy = false
	if r := Execute(ctx, f, h, second); r.Reason != "healthy" || len(f.rows) != 2 {
		t.Fatal(r)
	}
	roll := first
	roll.Action = "rollback"
	roll.RunID = uuid.NewString()
	roll.Previous = second.Candidate
	roll.Candidate = first.Candidate
	if r := Execute(ctx, f, h, roll); !r.Valid(roll) || r.Reason != "healthy" {
		t.Fatal(r)
	}
	for _, v := range f.rows {
		if v.Name == name(roll, roll.Candidate) {
			v.Config.Labels[owner+"project"] = uuid.NewString()
		}
	}
	n = f.mutations
	if r := Execute(ctx, f, h, roll); r.State != "unknown" || n != f.mutations {
		t.Fatal("unrelated container touched", r)
	}
}
