package application

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type recoveryCheck struct {
	Kind      string    `json:"kind"`
	RunID     string    `json:"runId"`
	Outcome   string    `json:"outcome"`
	Attempts  int       `json:"attempts"`
	CheckedAt time.Time `json:"checkedAt"`
}

type recoveryView struct {
	Enabled              bool            `json:"enabled"`
	Version              int64           `json:"version"`
	ConfigurationChanged bool            `json:"configurationChanged"`
	Rollback             string          `json:"rollback"`
	Checks               []recoveryCheck `json:"checks"`
}

// The same operator and asset grants are checked at registration and again
// at readback. A grant covers exactly one immutable plan.
func (a *App) recoveryAccess(ctx context.Context, actor, project, plan, ip string) (projectrelease.ReleasePlanDetail, error) {
	s := projectrelease.New(a.db)
	p, err := s.ReleasePlan(ctx, actor, project, plan)
	if err != nil {
		return p, err
	}
	switch p.Snapshot.Unit.Mode {
	case "files", "docker-compose", "iis-static", "iis-aspnet", "iis-proxy", "systemd", "windows-service":
	default:
		return p, fault.Invalid
	}
	if p.Snapshot.Unit.Mode == "files" && p.Snapshot.Unit.TargetOS != "linux" {
		return p, fault.Invalid
	}
	if err = s.AuthorizeEnvironment(ctx, actor, project, p.Snapshot.Unit.EnvironmentID, "operate"); err != nil {
		return p, err
	}
	for _, t := range p.Snapshot.Targets {
		if err = a.projectProbeAuthorization(ip)(ctx, actor, t.AssetID); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (a *App) routesProjectRecovery(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/plans/{planId}/recovery-policy"
	for _, method := range []string{"GET", "PUT"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var input struct {
				Enabled *bool `json:"enabled"`
				Version int64 `json:"version"`
			}
			if r.Method == "PUT" {
				if err = decode(w, r, &input); err != nil {
					return err
				}
				if input.Enabled == nil || input.Version < 0 {
					return fault.Invalid
				}
			}
			project, plan := r.PathValue("id"), r.PathValue("planId")
			out := recoveryView{Checks: []recoveryCheck{}}
			err = a.db.Within(r.Context(), func(c context.Context) error {
				p, e := a.recoveryAccess(c, user.ID, project, plan, sourceIP(r))
				if e != nil {
					return e
				}
				out.ConfigurationChanged = p.ConfigurationChanged
				out.Rollback = "previous_healthy"
				if p.Snapshot.Unit.Mode == "files" {
					out.Rollback = "reviewed_plan"
				}
				if p.Snapshot.Runtime != nil && p.Snapshot.Runtime.Deployment != nil {
					d := p.Snapshot.Runtime.Deployment
					if d.Systemd != nil && d.Systemd.EnvironmentOnly || d.WindowsService != nil && d.WindowsService.RuntimeConsumerUnit != "" {
						out.Rollback = "reviewed_plan"
					}
				}
				if r.Method == "PUT" {
					if *input.Enabled && p.ConfigurationChanged {
						return fault.Conflict
					}
					var updated int64
					if input.Version == 0 {
						tag, e := a.db.Exec(c, `INSERT INTO release_recovery_policies(project_id,plan_id,actor_id,source_ip,enabled) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, project, plan, user.ID, sourceIP(r), *input.Enabled)
						if e != nil {
							return e
						}
						updated = tag.RowsAffected()
					} else {
						tag, e := a.db.Exec(c, `UPDATE release_recovery_policies SET enabled=$3,actor_id=$4,source_ip=$5,version=version+1 WHERE plan_id=$1 AND version=$2`, plan, input.Version, *input.Enabled, user.ID, sourceIP(r))
						if e != nil {
							return e
						}
						updated = tag.RowsAffected()
					}
					if updated != 1 {
						return fault.Conflict
					}
					if e = a.audit.Detail(c, user.ID, "project.recovery.policy_updated", requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan}); e != nil {
						return e
					}
				}
				e = a.db.Row(c, `SELECT enabled,version FROM release_recovery_policies WHERE plan_id=$1`, plan).Scan(&out.Enabled, &out.Version)
				if errors.Is(e, pgx.ErrNoRows) {
					return nil
				}
				if e != nil {
					return e
				}
				rows, e := a.db.Rows(c, `SELECT run_kind,run_id,outcome,attempts,checked_at FROM release_recovery_checks WHERE plan_id=$1 ORDER BY checked_at DESC,run_id LIMIT 100`, plan)
				if e != nil {
					return e
				}
				defer rows.Close()
				for rows.Next() {
					var v recoveryCheck
					if e = rows.Scan(&v.Kind, &v.RunID, &v.Outcome, &v.Attempts, &v.CheckedAt); e != nil {
						return e
					}
					out.Checks = append(out.Checks, v)
				}
				return rows.Err()
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, out)
			return nil
		})
	}
}

type recoveryWork struct {
	Project, Plan, Kind, Run, Operator, IP, Requester, Lease string
	Version                                                  int64
	Attempts                                                 int
	Exhausted                                                bool
}

// A claimed check can be repeated safely after a control-plane crash. The
// lease protects the result and notification from stale or concurrent workers.
func (a *App) claimRecovery(ctx context.Context, due time.Time) (v recoveryWork, err error) {
	err = a.db.Within(ctx, func(c context.Context) error {
		// Repair a check if the run receipt committed just before a worker restart.
		if _, e := a.db.Exec(c, `UPDATE release_recovery_checks k SET outcome='receipt_confirmed',checked_at=clock_timestamp() FROM release_recovery_runs r WHERE k.outcome IN ('checking','retry') AND k.plan_id=r.plan_id AND k.run_kind=r.kind AND k.run_id=r.id AND r.state IN ('succeeded','failed')`); e != nil {
			return e
		}
		e := a.db.Row(c, `SELECT p.project_id,p.plan_id,r.kind,r.id,p.actor_id,host(p.source_ip),r.actor_id,p.version,
 COALESCE(k.attempts=6 AND k.policy_version=p.version,false)
 FROM release_recovery_policies p JOIN release_recovery_runs r USING(project_id,plan_id)
 LEFT JOIN release_recovery_checks k ON k.plan_id=p.plan_id AND k.run_kind=r.kind AND k.run_id=r.id
 WHERE p.enabled AND r.state='unknown' AND r.reason<>'restored_requires_review' AND r.deadline<=$1
 AND (k.run_id IS NULL OR k.policy_version<>p.version OR (k.outcome IN ('checking','retry') AND k.next_at<=$1))
 ORDER BY COALESCE(k.next_at,r.deadline),p.plan_id,r.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`, due).Scan(&v.Project, &v.Plan, &v.Kind, &v.Run, &v.Operator, &v.IP, &v.Requester, &v.Version, &v.Exhausted)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		return a.db.Row(c, `INSERT INTO release_recovery_checks AS k(plan_id,run_kind,run_id,policy_version,attempts,outcome,lease,next_at)
 VALUES($1,$2,$3,$4,1,'checking',gen_random_uuid(),clock_timestamp()+interval '2 minutes')
 ON CONFLICT(plan_id,run_kind,run_id) DO UPDATE SET policy_version=$4,attempts=CASE WHEN k.policy_version=$4 THEN LEAST(6,k.attempts+1) ELSE 1 END,
 outcome='checking',lease=excluded.lease,next_at=excluded.next_at,checked_at=clock_timestamp()
 WHERE k.policy_version<>$4 OR (k.outcome IN ('checking','retry') AND k.next_at<=$5) RETURNING attempts,lease`, v.Plan, v.Kind, v.Run, v.Version, due).Scan(&v.Attempts, &v.Lease)
	})
	if err == nil && v.Plan == "" {
		err = pgx.ErrNoRows
	}
	return
}

func (a *App) recoverInterrupted(ctx context.Context, v recoveryWork) error {
	outcome := "retry"
	err := a.db.Within(ctx, func(c context.Context) error {
		if e := a.sourceActor(c, v.Operator); e != nil {
			return e
		}
		var active bool
		if e := a.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_recovery_policies WHERE plan_id=$1 AND version=$2 AND enabled)`, v.Plan, v.Version).Scan(&active); e != nil {
			return e
		}
		if !active {
			return fault.Denied
		}
		p, e := a.recoveryAccess(c, v.Operator, v.Project, v.Plan, v.IP)
		if e == nil && p.ConfigurationChanged {
			outcome = "configuration_drift"
		}
		return e
	})
	if err == nil && outcome == "retry" && !v.Exhausted {
		switch v.Kind {
		case "files":
			err = a.reconcileProjectFiles(ctx, v.Operator, v.Project, v.Run, v.IP, v.Lease)
		case "systemd":
			err = a.reconcileProjectServices(ctx, v.Operator, v.Project, v.Run, v.IP, v.Lease)
		case "windows-service":
			err = a.checkWindowsRecovery(ctx, a.windowsStore(v.Lease, v.IP), v.Operator, v.Project, v.Run, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(v.IP)), true)
		default:
			err = fault.Invalid
		}
		if err == nil {
			outcome = "receipt_confirmed"
		}
	}
	if errors.Is(err, fault.Denied) || outcome == "retry" && v.Attempts >= 6 {
		outcome = "needs_review"
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return a.db.Within(ctx, func(c context.Context) error {
		tag, e := a.db.Exec(c, `UPDATE release_recovery_checks k SET outcome=$4,checked_at=clock_timestamp(),next_at=clock_timestamp()+($5*interval '1 minute')
 FROM release_recovery_policies p WHERE k.plan_id=p.plan_id AND p.enabled AND p.version=k.policy_version AND k.plan_id=$1 AND k.run_kind=$2 AND k.lease=$3`, v.Plan, v.Kind, v.Lease, outcome, v.Attempts*v.Attempts)
		if e != nil || tag.RowsAffected() == 0 {
			return e
		}
		if outcome == "configuration_drift" || outcome == "needs_review" {
			return a.notifications().EnqueueProjectRelease(c, v.Kind, v.Run, v.Requester, "attention")
		}
		return nil
	})
}

func (a *App) RunProjectRecoveryMaintenance(ctx context.Context) {
	for ctx.Err() == nil {
		if !a.config.ProjectReleaseDisabled && !a.maintenance.Load() {
			for n := 0; n < 16 && ctx.Err() == nil && !a.maintenance.Load(); n++ {
				v, e := a.claimRecovery(ctx, time.Now().UTC())
				if errors.Is(e, pgx.ErrNoRows) {
					break
				}
				if e != nil {
					if ctx.Err() == nil {
						slog.Error("release recovery queue lookup failed")
					}
					break
				}
				c, cancel := context.WithTimeout(ctx, 55*time.Second)
				e = a.recoverInterrupted(c, v)
				cancel()
				if e != nil && ctx.Err() == nil {
					slog.Error("release recovery readback incomplete", "runId", v.Run)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}
