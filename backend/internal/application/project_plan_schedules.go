package application

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

func (a *App) routesProjectPlanSchedules(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plan-schedules"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.PlanSchedules
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.PlanSchedules(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.PlanScheduleInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var out projectrelease.PlanSchedule
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var replay bool
			var e error
			out, replay, e = service.CreatePlanSchedule(ctx, user.ID, r.PathValue("id"), sourceIP(r), in, a.promotionAssetAccess(user, sourceIP(r)))
			if e != nil {
				return promotionProblem(e)
			}
			if replay {
				return nil
			}
			return a.audit.Detail(ctx, user.ID, "project.plan_schedules.registered", requestID(r), sourceIP(r), map[string]string{"projectId": out.ProjectID, "scheduleId": out.ID, "unitId": out.UnitID, "sourcePlanId": out.SourcePlanID, "scheduledAt": out.ScheduledAt.UTC().Format(time.RFC3339Nano)})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path+"/{scheduleId}/cancel", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			Version int64 `json:"version"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var out projectrelease.PlanSchedule
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.CancelPlanSchedule(ctx, user.ID, r.PathValue("id"), r.PathValue("scheduleId"), in.Version)
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.plan_schedules.canceled", requestID(r), sourceIP(r), map[string]string{"projectId": out.ProjectID, "scheduleId": out.ID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
}

// Only business rejections are terminal. Unknown database, I/O and audit
// errors roll the whole transaction back for another pass inside the window.
func planScheduleReason(err error) string {
	var pg *pgconn.PgError
	var platform *projectrelease.PlatformMismatchError
	switch {
	case errors.Is(err, fault.Denied), errors.Is(err, pgx.ErrNoRows):
		return "permission_denied"
	case errors.Is(err, projectrelease.ErrScheduleConfigurationChanged):
		return "configuration_changed"
	case errors.Is(err, projectrelease.ErrPromotionUnverified):
		return "promotion_unverified"
	case errors.Is(err, fault.Invalid), errors.As(err, &platform):
		return "invalid"
	case errors.Is(err, fault.Conflict):
		return "conflict"
	case errors.As(err, &pg) && pg.Code == "23505":
		return "conflict"
	}
	return ""
}

func (a *App) processPlanSchedule(ctx context.Context, key projectrelease.PlanScheduleKey) error {
	if a.config.ProjectReleaseDisabled || !a.enterRequest() {
		return nil
	}
	defer a.requests.RUnlock()
	service := projectrelease.New(a.db)
	return a.db.Within(ctx, func(c context.Context) error {
		item, err := service.LockDuePlanSchedule(c, key)
		if err != nil || item == nil {
			return err
		}
		finish := func(state, reason, plan string) error {
			if err := service.FinishPlanSchedule(c, item, state, reason, plan); err != nil {
				return err
			}
			fields := map[string]string{"projectId": item.ProjectID, "scheduleId": item.ID, "unitId": item.UnitID, "sourcePlanId": item.SourcePlanID, "state": state}
			if reason != "" {
				fields["reason"] = reason
			}
			if plan != "" {
				fields["planId"] = plan
			}
			return a.audit.Detail(c, item.ActorID, "project.plan_schedules."+state, item.ID, item.SourceIP, fields)
		}
		if item.Expired {
			return finish("missed", "expired", "")
		}
		release, ok := a.tryHeavy()
		if !ok {
			return nil
		}
		defer release()
		// Preserve both row locks while undoing a unique-constraint violation,
		// a partial draft, or a draft that finished after its deadline.
		if _, err = a.db.Exec(c, "SAVEPOINT scheduled_draft"); err != nil {
			return err
		}
		plan, err := a.authorizedScheduledDraft(c, service, item)
		if err == nil {
			err = finish("created", "", plan.ID)
			if err == nil {
				return nil
			}
			// Audit or infrastructure failures must roll back the entire attempt.
			if !errors.Is(err, projectrelease.ErrScheduleExpired) {
				return err
			}
		}
		failure := planScheduleReason(err)
		expired := errors.Is(err, projectrelease.ErrScheduleExpired)
		if !expired && failure == "" {
			return err
		}
		if _, e := a.db.Exec(c, "ROLLBACK TO SAVEPOINT scheduled_draft"); e != nil {
			return e
		}
		if !expired {
			e := finish("failed", failure, "")
			if !errors.Is(e, projectrelease.ErrScheduleExpired) {
				return e
			}
		}
		return finish("missed", "expired", "")
	})
}

func (a *App) authorizedScheduledDraft(ctx context.Context, s *projectrelease.Service, item *projectrelease.DuePlanSchedule) (projectrelease.ReleasePlanDetail, error) {
	var empty projectrelease.ReleasePlanDetail
	if !item.OwnerActive {
		return empty, fault.Denied
	}
	subject, err := a.identity.Subject(ctx, item.ActorID)
	if err != nil {
		return empty, err
	}
	if !subject.Enabled {
		return empty, fault.Denied
	}
	if err = a.allowed(ctx, &subject.User, "project.manage"); err != nil {
		return empty, err
	}
	return s.ScheduledPromotionDraft(ctx, item, a.promotionAssetAccess(&subject.User, item.SourceIP))
}

func (a *App) RunProjectPlanScheduleMaintenance(ctx context.Context) {
	var cursor projectrelease.PlanScheduleKey
	for ctx.Err() == nil {
		if !a.config.ProjectReleaseDisabled && !a.maintenance.Load() {
			page, err := projectrelease.New(a.db).DuePlanSchedules(ctx, cursor)
			if err != nil && ctx.Err() == nil {
				slog.Error("scheduled release plan lookup incomplete")
			}
			for _, key := range page {
				if ctx.Err() != nil {
					return
				}
				c, cancel := context.WithTimeout(ctx, 15*time.Second)
				err := a.processPlanSchedule(c, key)
				cancel()
				if err != nil && ctx.Err() == nil {
					slog.Error("scheduled release plan transaction incomplete", "scheduleId", key.ID)
				}
				cursor = key
			}
			if len(page) == projectrelease.PlanSchedulePageSize {
				// Drain later due pages immediately, even when earlier projects were locked.
				continue
			}
			cursor = projectrelease.PlanScheduleKey{}
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
