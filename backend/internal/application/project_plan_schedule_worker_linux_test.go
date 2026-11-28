//go:build linux

package application

import (
	"context"
	"testing"
	"time"
)

// Control persisted wall-clock times in the isolated test database. Both
// columns use the same PostgreSQL statement timestamp, even across a lock wait.
func (f *planScheduleFixture) moveSchedule(t *testing.T, id string, seconds int) {
	t.Helper()
	f.exec(t, `UPDATE release_plan_schedules SET scheduled_at=statement_timestamp()+$2::int*interval '1 second',
		expires_at=statement_timestamp()+$2::int*interval '1 second'+interval '10 minutes'
		WHERE id=$1 AND state='pending'`, id, seconds)
}

func (f *planScheduleFixture) waitSchedule(t *testing.T, id, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		var state, reason string
		if err := f.pool.QueryRow(ctx, "SELECT state,reason FROM release_plan_schedules WHERE id=$1", id).Scan(&state, &reason); err != nil {
			t.Fatal(err)
		}
		if state == want {
			return
		}
		if state != "pending" {
			t.Fatalf("schedule %s: got %s/%s, want %s", id, state, reason, want)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("worker did not reach %s: %v", want, ctx.Err())
		case <-tick.C:
		}
	}
}

func (f *planScheduleFixture) assertDrafts(t *testing.T, count int) {
	t.Helper()
	var plans, promotions, runs, reviews int
	err := f.pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM release_plans WHERE unit_id=$1),
		(SELECT count(*) FROM operation_logs l JOIN release_plan_schedules s ON s.id::text=l.details->>'scheduleId'
		 JOIN release_plans p ON p.id=s.plan_id AND p.id::text=l.details->>'planId'
		 WHERE p.unit_id=$1 AND s.unit_id=p.unit_id AND s.state='created' AND l.action='project.plan_schedules.created'),
		(SELECT count(*) FROM release_file_runs WHERE unit_id=$1),
		(SELECT count(*) FROM release_plan_reviews r JOIN release_plans p ON p.id=r.plan_id WHERE p.unit_id=$1)`, f.dest).
		Scan(&plans, &promotions, &runs, &reviews)
	if err != nil || plans != count || promotions != count || runs != 0 || reviews != 0 {
		t.Fatalf("destination plans=%d promotions=%d runs=%d reviews=%d, expected %d drafts only: %v", plans, promotions, runs, reviews, count, err)
	}
}

func (f *planScheduleFixture) startScheduleSupervisor(t *testing.T) {
	t.Helper()
	life, cancel := context.WithCancel(context.Background())
	f.app.StartBackgroundServices(life)
	t.Cleanup(func() {
		cancel()
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := f.app.pauseBackground(ctx); err != nil {
			t.Error(err)
		}
	})
}

func TestProjectPlanScheduleWorkerResumeAndCompetition(t *testing.T) {
	f := newPlanScheduleFixture(t)
	f.success(t)
	late := f.schedule(t, time.Now().UTC().Add(time.Hour))
	f.moveSchedule(t, late, -601)
	f.startScheduleSupervisor(t)
	f.waitSchedule(t, late, "missed")
	f.assertDrafts(t, 0)

	// Stop the actual supervisor, let a schedule become due while it is down,
	// then release two controllers simultaneously against the same due record.
	drain, done := context.WithTimeout(t.Context(), 10*time.Second)
	err := f.app.pauseBackground(drain)
	done()
	if err != nil {
		t.Fatal(err)
	}
	id := f.schedule(t, time.Now().UTC().Add(time.Hour))
	f.moveSchedule(t, id, -60)
	block, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback(context.Background())
	if _, err := block.Exec(t.Context(), "LOCK TABLE release_plan_schedules IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	f.app.resumeBackground()
	other := New(f.pool, f.app.config)
	life, cancel := context.WithCancel(t.Context())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		other.RunProjectPlanScheduleMaintenance(life)
	}()
	defer func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Error("competing worker did not stop")
		}
	}()
	// pg_locks proves both database connections have reached the scanner,
	// independent of goroutine scheduling or the scanner's ticker phase.
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	for {
		var waiting int
		if err := block.QueryRow(ctx, `SELECT count(DISTINCT pid) FROM pg_locks
			WHERE relation='release_plan_schedules'::regclass AND NOT granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("controllers did not both reach the pending schedule")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := block.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.waitSchedule(t, id, "created")
	f.assertDrafts(t, 1)
	var valid bool
	if err := f.pool.QueryRow(t.Context(), `SELECT plan_id IS NOT NULL AND reason='' AND finished_at>=scheduled_at
		AND finished_at<expires_at FROM release_plan_schedules WHERE id=$1`, id).Scan(&valid); err != nil || !valid {
		t.Fatalf("created schedule has no in-window draft receipt: %v", err)
	}
}

func TestProjectPlanScheduleWorkerRestore(t *testing.T) {
	for _, scope := range []string{"full", "control-plane"} {
		t.Run(scope, func(t *testing.T) {
			f := newPlanScheduleFixture(t)
			f.success(t)
			id := f.schedule(t, time.Now().UTC().Add(time.Hour))
			f.moveSchedule(t, id, -1)
			if err := f.app.QuarantineRestoredState(t.Context(), "scheduled-plan-restore", scope); err != nil {
				t.Fatal(err)
			}
			f.startScheduleSupervisor(t)
			f.waitSchedule(t, id, "canceled")
			var reason string
			var noPlan bool
			err := f.pool.QueryRow(t.Context(), "SELECT reason,plan_id IS NULL FROM release_plan_schedules WHERE id=$1", id).Scan(&reason, &noPlan)
			if err != nil || reason != "restored" || !noPlan {
				t.Fatalf("unexpected restored schedule reason=%s noPlan=%v: %v", reason, noPlan, err)
			}
			f.assertDrafts(t, 0)
		})
	}
}

func TestProjectPlanScheduleWorkerCrossesDeadlineAndKeepsPolling(t *testing.T) {
	f := newPlanScheduleFixture(t)
	f.success(t)
	id := f.schedule(t, time.Now().UTC().Add(time.Hour))
	block, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback(context.Background())
	if _, err := block.Exec(t.Context(), "LOCK TABLE release_plans IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	f.moveSchedule(t, id, -592) // Eight seconds until expiry.
	f.startScheduleSupervisor(t)

	// Pause the actual INSERT after the worker has validated this schedule,
	// then allow it to resume only after the database clock crosses expiry.
	ctx, stop := context.WithTimeout(t.Context(), 16*time.Second)
	defer stop()
	sawInsert := false
	for {
		var waiting, expired bool
		err := block.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE relation='release_plans'::regclass
			AND mode='RowExclusiveLock' AND NOT granted), clock_timestamp()>=expires_at FROM release_plan_schedules WHERE id=$1`, id).Scan(&waiting, &expired)
		if err != nil {
			t.Fatal(err)
		}
		if expired {
			if !sawInsert {
				t.Fatal("worker did not reach the draft INSERT while the schedule was eligible")
			}
			break
		}
		sawInsert = sawInsert || waiting
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := block.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.waitSchedule(t, id, "missed")
	f.assertDrafts(t, 0)
	var recorded bool
	err = f.pool.QueryRow(t.Context(), `SELECT reason='expired' AND plan_id IS NULL AND finished_at>=expires_at
		AND (SELECT count(*) FROM operation_logs WHERE action='project.plan_schedules.missed' AND details->>'scheduleId'=$1::text)=1
		FROM release_plan_schedules WHERE id=$1::uuid`, id).Scan(&recorded)
	if err != nil || !recorded {
		t.Fatalf("expired attempt did not record a single missed receipt: %v", err)
	}

	// The same supervisor now has to find a newly registered future schedule
	// on a later tick. Its completion time must lie inside the delivery window.
	next := f.schedule(t, time.Now().UTC().Add(time.Hour))
	f.moveSchedule(t, next, 2)
	f.waitSchedule(t, next, "created")
	err = f.pool.QueryRow(t.Context(), `SELECT finished_at>=scheduled_at AND finished_at<expires_at
		FROM release_plan_schedules WHERE id=$1`, next).Scan(&recorded)
	if err != nil || !recorded {
		t.Fatalf("later tick dispatched outside its window: %v", err)
	}
	f.assertDrafts(t, 1)
}
