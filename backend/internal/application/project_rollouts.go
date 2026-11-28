package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func rolloutProblem(err error) error {
	switch {
	case errors.Is(err, projectrelease.ErrRolloutGate):
		return problem(409, "rollout_gate", "请检查已接纳的运行、当前批次和恢复说明。")
	case errors.Is(err, projectrelease.ErrRolloutCapacity):
		return problem(409, "rollout_capacity", "可用实例不足或缺少本批次的摘流确认。")
	case errors.Is(err, projectrelease.ErrRolloutReceipt):
		return problem(409, "rollout_receipt", "需要与当前已安装修订一致的成功回执。请先核实未决运行。")
	default:
		return err
	}
}
func (a *App) routesProjectRollouts(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	s := projectrelease.New(a.db)
	const path = "/api/projects/{id}/rollouts"
	register := func(pattern, op string) {
		h(pattern, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			project, id := r.PathValue("id"), r.PathValue("rolloutId")
			var in projectrelease.RolloutInput
			var change projectrelease.RolloutAction
			if op == "create" {
				if err = decode(w, r, &in); err != nil {
					return err
				}
			}
			if op == "change" {
				if err = decode(w, r, &change); err != nil {
					return err
				}
			}
			var out any
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				auth := func(c context.Context, asset string) error {
					_, e := a.projectTargetAsset(c, user, asset, sourceIP(r))
					return e
				}
				switch op {
				case "list":
					items, e := s.Rollouts(ctx, user.ID, project)
					out = map[string]any{"items": items}
					return e
				case "get":
					detail, e := s.RolloutDetail(ctx, user.ID, project, id, auth)
					out = detail
					return e
				}
				var detail projectrelease.RolloutDetail
				var e error
				action := r.PathValue("action")
				if op == "create" {
					detail, e = s.CreateRollout(ctx, user.ID, project, in, auth)
					action = "created"
				} else {
					detail, e = s.ChangeRollout(ctx, user.ID, project, id, action, change, auth)
				}
				if e != nil {
					return rolloutProblem(e)
				}
				out = detail
				return a.audit.Detail(ctx, user.ID, "project.rollouts."+action, requestID(r), sourceIP(r), map[string]string{"projectId": project, "rolloutId": detail.ID, "state": detail.State})
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, out)
			return nil
		})
	}
	register("GET "+path, "list")
	register("POST "+path, "create")
	register("GET "+path+"/{rolloutId}", "get")
	register("POST "+path+"/{rolloutId}/{action}", "change")
}
