package projectrelease

import (
	"github.com/google/uuid"
	"slices"
	"testing"
)

func TestOrderRolloutDependenciesAndInvalidGraphs(t *testing.T) {
	a, b, c := uuid.NewString(), uuid.NewString(), uuid.NewString()
	chain := []RolloutStep{{PlanID: c, DependsOn: []string{b}}, {PlanID: b, DependsOn: []string{a}}, {PlanID: a}}
	order, err := orderRollout(chain)
	if err != nil || !slices.Equal(order, []string{a, b, c}) {
		t.Fatal(order, err)
	}
	for _, input := range [][]RolloutStep{
		{{PlanID: a, DependsOn: []string{a}}},
		{{PlanID: a, DependsOn: []string{b}}, {PlanID: b, DependsOn: []string{a}}},
		{{PlanID: a, DependsOn: []string{c}}, {PlanID: b}},
		{{PlanID: a, DependsOn: []string{b, b}}, {PlanID: b}},
		{{PlanID: a}, {PlanID: a}},
	} {
		if _, err = orderRollout(input); err == nil {
			t.Fatal("accepted invalid dependencies", input)
		}
	}
}

func TestRolloutCapacityIsPerUnitAndBatch(t *testing.T) {
	d := RolloutDetail{Rollout: Rollout{Batch: 1, MinAvailable: 1, TrafficMode: "external-drain"}, Targets: []RolloutTarget{{UnitID: "a", Batch: 1}, {UnitID: "a", Batch: 1}, {UnitID: "a", Batch: 2}, {UnitID: "b", Batch: 3}}}
	for _, n := range []int{0, 2, 3, 4} {
		if rolloutCapacity(d, RolloutAction{Healthy: &n, Drained: true, Note: "operator checked"}, true) == nil {
			t.Fatal("capacity accepted", n)
		}
	}
	n := 1
	if rolloutCapacity(d, RolloutAction{Healthy: &n}, true) == nil {
		t.Fatal("missing drain")
	}
	if err := rolloutCapacity(d, RolloutAction{Healthy: &n, Drained: true, Note: "operator checked"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestRolloutRuntimeMatchesConcreteHandlers(t *testing.T) {
	for _, tc := range []struct {
		os, mode string
		want     bool
	}{{"windows", "files", false}, {"linux", "files", true}, {"windows", "iis-proxy", true}, {"linux", "iis-proxy", false}, {"windows", "windows-service", true}, {"linux", "systemd", true}, {"windows", "task", false}} {
		unit := Unit{UnitInput: UnitInput{TargetOS: tc.os, Mode: tc.mode}}
		if got := rolloutRuntimeSupported(unit); got != tc.want {
			t.Errorf("%s/%s: %v", tc.os, tc.mode, got)
		}
	}
}
