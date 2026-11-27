package application

import (
	"context"
	"net/http"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

func (a *App) exportLocalTaskDefinition(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	project, id := r.PathValue("id"), r.PathValue("planId")
	service := projectrelease.New(a.db)
	var out projecttaskoutput.Definition
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := service.ReleasePlan(ctx, user.ID, project, id)
		if err != nil {
			return err
		}
		if !plan.CanEdit {
			return fault.Denied
		}
		view, err := a.projectPlanView(ctx, user, sourceIP(r), plan)
		if err != nil {
			return err
		}
		if view.SnapshotRedacted {
			return fault.Denied
		}
		if plan.ConfigurationChanged {
			return fault.Conflict
		}
		reviews, err := service.PlanReviews(ctx, user.ID, project, id)
		if err != nil {
			return err
		}
		if !reviews.CanRequest {
			return fault.Denied
		}
		if reviews.RequireApproval {
			return fault.Conflict
		}
		s := plan.Snapshot
		cfg := s.Runtime
		if s.Unit.Mode != "task" || (s.Unit.TargetOS != "linux" && s.Unit.TargetOS != "windows") || (s.Environment.Tier != "test" && s.Environment.Tier != "staging") ||
			len(s.Variables) != 0 || cfg == nil || cfg.Process == nil || cfg.TaskResult == nil ||
			(cfg.TaskSchedule != nil && cfg.TaskSchedule.Owner != "system") ||
			projectrelease.ValidateRuntime(s.Unit, cfg) != nil || !projecttaskoutput.ValidNames(cfg.TaskResult.RequiredFiles) {
			return fault.Conflict
		}
		out = localTaskDefinition(plan)
		return nil
	})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", `attachment; filename="task-`+out.PlanID+`.json"`)
	writeJSON(w, http.StatusOK, out)
	return nil
}

func localTaskDefinition(plan projectrelease.ReleasePlanDetail) projecttaskoutput.Definition {
	s := plan.Snapshot
	cfg := s.Runtime
	process := cfg.Process
	return projecttaskoutput.Definition{
		Format: projecttaskoutput.DefinitionFormat, PlanID: plan.ID, SnapshotSHA256: plan.SnapshotSHA256,
		TargetOS: s.Unit.TargetOS, TargetArch: s.Unit.TargetArch, TaskResult: *cfg.TaskResult,
		Process: projecttaskoutput.Command{
			Executable: process.Executable, Arguments: process.Arguments, WorkingDirectory: process.WorkingDirectory,
			RunTimeoutSeconds: process.RunTimeoutSeconds, StopTimeoutSeconds: process.StopTimeoutSeconds,
		},
	}
}
