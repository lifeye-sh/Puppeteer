package application

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectkube"
)

type kubeRun struct {
	ID             string `json:"id"`
	State          string `json:"state"`
	Previous       string `json:"previousImage"`
	UID            string `json:"-"`
	PreviousMarker string `json:"-"`
	RollbackMarker string `json:"-"`
}
type kubeItem struct {
	projectkube.Target
	Run         *kubeRun `json:"run,omitempty"`
	Authorized  bool     `json:"authorized"`
	LastFailure string   `json:"lastFailure,omitempty"`
}
type kubeList struct {
	Items      []kubeItem `json:"items"`
	CanDeploy  bool       `json:"canDeploy"`
	CanOperate bool       `json:"canOperate"`
}
type kubeAction struct {
	AssetID  string `json:"assetId"`
	Action   string `json:"action"`
	ReviewID string `json:"reviewId"`
}

func (a *App) kubeRuns(ctx context.Context, s *projectrelease.Service, actor, project string, d projectrelease.ReleasePlanDetail) (kubeList, error) {
	var result kubeList
	if d.Snapshot.Unit.Mode != "kubernetes" || len(d.Snapshot.Variables) > 0 || d.Snapshot.Runtime != nil {
		return result, fault.Conflict
	}
	access, e := s.EnvironmentAccess(ctx, actor, project, d.Snapshot.Environment.ID)
	if e != nil {
		return result, e
	}
	result.CanDeploy = access.Deploy && !d.ConfigurationChanged
	result.CanOperate = access.Operate
	art, data, e := s.ArtifactData(ctx, actor, project, d.Snapshot.Artifact.ArtifactID)
	if e != nil {
		return result, e
	}
	if art.SHA256 != d.Snapshot.Artifact.SHA256 {
		return result, fault.Conflict
	}
	ids := make([]string, 0, len(d.Snapshot.Targets))
	for _, t := range d.Snapshot.Targets {
		ids = append(ids, t.AssetID)
	}
	targets, e := projectkube.ReadManifest(data, ids)
	if e != nil {
		return result, fault.Invalid
	}
	rows, e := a.db.Rows(ctx, `SELECT asset_id,id,state,workload_uid,previous_image,previous_marker,rollback_marker FROM release_kubernetes_runs WHERE project_id=$1 AND plan_id=$2`, project, d.ID)
	if e != nil {
		return result, e
	}
	defer rows.Close()
	runs := make(map[string]*kubeRun)
	for rows.Next() {
		var asset string
		var r kubeRun
		if e = rows.Scan(&asset, &r.ID, &r.State, &r.UID, &r.Previous, &r.PreviousMarker, &r.RollbackMarker); e != nil {
			return result, e
		}
		runs[asset] = &r
	}
	if e = rows.Err(); e != nil {
		return result, e
	}
	failures, e := a.db.Rows(ctx, `SELECT asset_id,outcome FROM release_kubernetes_attempts WHERE plan_id=$1 AND outcome<>'ok'`, d.ID)
	if e != nil {
		return result, e
	}
	defer failures.Close()
	lastFailure := map[string]string{}
	for failures.Next() {
		var asset, outcome string
		if e = failures.Scan(&asset, &outcome); e != nil {
			return result, e
		}
		lastFailure[asset] = outcome
	}
	if e = failures.Err(); e != nil {
		return result, e
	}
	for _, target := range targets {
		_, e = projectkube.Load(os.Getenv("NT_RELEASE_KUBERNETES_CONFIG"), project, d.UnitID, target)
		result.Items = append(result.Items, kubeItem{Target: target, Run: runs[target.AssetID], Authorized: e == nil, LastFailure: lastFailure[target.AssetID]})
	}
	return result, nil
}

func kubeFault(e error) error {
	switch {
	case errors.Is(e, projectkube.ErrGrant):
		return problem(403, "kubernetes_grant", "目标集群未授权或凭据不可用")
	case errors.Is(e, projectkube.ErrOwnership):
		return problem(409, "kubernetes_drift", "目标资源归属、版本或状态已变化，请重新观察")
	case errors.Is(e, projectkube.ErrCluster):
		return problem(502, "kubernetes_unavailable", "未能确认集群操作结果，请观察后重试")
	default:
		return e
	}
}

func (a *App) routesProjectKubernetes(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/plans/{planId}/kubernetes"
	service := projectrelease.New(a.db)
	for _, method := range []string{"GET", "POST"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			actor, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			project, plan := r.PathValue("id"), r.PathValue("planId")
			if !projectrelease.ValidID(project) || !projectrelease.ValidID(plan) {
				return fault.Invalid
			}
			var input kubeAction
			if r.Method == "POST" {
				if e = decode(w, r, &input); e != nil {
					return e
				}
				if !projectrelease.ValidID(input.AssetID) || !slices.Contains([]string{"deploy", "observe", "rollback", "retire"}, input.Action) {
					return fault.Invalid
				}
			}
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			var result any
			// Persist the original image and intent before sending a Kubernetes PATCH.
			// After a timeout or restart the same request reconciles the live run marker.
			perform := func(change bool) error {
				operation := func(ctx context.Context) error {
					if r.Method == "POST" {
						var locked string
						if e := a.db.Row(ctx, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, project).Scan(&locked); e != nil {
							return e
						}
					}
					d, e := service.ReleasePlan(ctx, actor.ID, project, plan)
					if e != nil {
						return e
					}
					for _, t := range d.Snapshot.Targets {
						if e = auth(ctx, actor.ID, t.AssetID); e != nil {
							return e
						}
					}
					list, e := a.kubeRuns(ctx, service, actor.ID, project, d)
					if e != nil {
						return e
					}
					if r.Method == "GET" {
						result = list
						return nil
					}
					var item *kubeItem
					for i := range list.Items {
						if list.Items[i].AssetID == input.AssetID {
							item = &list.Items[i]
							break
						}
					}
					if item == nil {
						return fault.Denied
					}
					if input.Action == "deploy" || input.Action == "rollback" {
						if e = service.ValidatePlanReview(ctx, actor.ID, project, plan, input.ReviewID, auth); e != nil {
							return e
						}
					} else if e = service.AuthorizeEnvironment(ctx, actor.ID, project, d.Snapshot.Environment.ID, "operate"); e != nil {
						return e
					}
					run := item.Run
					previousState := ""
					if run != nil {
						previousState = run.State
					}
					if input.Action == "retire" {
						if run == nil {
							return fault.Conflict
						}
						run.State = "superseded"
					} else {
						connector, e := projectkube.Load(os.Getenv("NT_RELEASE_KUBERNETES_CONFIG"), project, d.UnitID, item.Target)
						if e != nil {
							return e
						}
						live, e := connector.Observe(ctx)
						if e != nil {
							return e
						}
						if run == nil {
							if input.Action != "deploy" || change {
								return fault.Conflict
							}
							run = &kubeRun{State: "prepared", Previous: live.Image, PreviousMarker: live.Marker, UID: live.UID}
							e = a.db.Row(ctx, `INSERT INTO release_kubernetes_runs(project_id,plan_id,asset_id,cluster_name,namespace,deployment,workload_uid,previous_image,previous_marker,started_by,state)
       VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'prepared') RETURNING id,rollback_marker`, project, plan, item.AssetID, item.Cluster, item.Namespace, item.Deployment, live.UID, live.Image, live.Marker, actor.ID).Scan(&run.ID, &run.RollbackMarker)
							if e != nil {
								return e
							}
						} else {
							if run.UID != live.UID {
								return projectkube.ErrOwnership
							}
							if e = kubeAdvance(ctx, connector, run, live, item.Image, input.Action, change); e != nil {
								return e
							}
						}
					}
					result = run
					if previousState == run.State {
						return nil
					}
					_, e = a.db.Exec(ctx, `UPDATE release_kubernetes_runs SET state=$2,updated_at=clock_timestamp() WHERE id=$1`, run.ID, run.State)
					if e != nil {
						return e
					}
					return a.audit.Detail(ctx, actor.ID, "project.kubernetes."+input.Action, requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan, "assetId": item.AssetID, "runId": run.ID, "cluster": item.Cluster, "namespace": item.Namespace, "deployment": item.Deployment, "previous": previousState, "state": run.State})
				}
				// A connector error may precede the first Deployment read. Persist it
				// per target while holding the same project lock as a successful retry.
				var remoteErr error
				txErr := a.db.Within(r.Context(), func(ctx context.Context) error {
					err := operation(ctx)
					if r.Method != "POST" {
						return err
					}
					outcome := "ok"
					switch {
					case errors.Is(err, projectkube.ErrGrant):
						outcome = "denied"
					case errors.Is(err, projectkube.ErrOwnership):
						outcome = "drift"
					case errors.Is(err, projectkube.ErrCluster):
						outcome = "unavailable"
					case err != nil:
						return err
					}
					remoteErr = err
					_, err = a.db.Exec(ctx, `INSERT INTO release_kubernetes_attempts(plan_id,asset_id,action,outcome) VALUES($1,$2,$3,$4)
						ON CONFLICT(plan_id,asset_id) DO UPDATE SET action=excluded.action,outcome=excluded.outcome,attempted_at=clock_timestamp()`, plan, input.AssetID, input.Action, outcome)
					if err == nil && remoteErr != nil {
						return a.audit.Detail(ctx, actor.ID, "project.kubernetes.attempt", requestID(r), sourceIP(r), map[string]string{"planId": plan, "assetId": input.AssetID, "action": input.Action, "outcome": outcome})
					}
					return err
				})
				if txErr != nil {
					return txErr
				}
				return remoteErr
			}
			if e = perform(false); e != nil {
				return kubeFault(e)
			}
			if input.Action == "deploy" || input.Action == "rollback" {
				if e = perform(true); e != nil {
					return kubeFault(e)
				}
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, result)
			return nil
		})
	}
}

func kubeAdvance(ctx context.Context, c *projectkube.Connector, run *kubeRun, live projectkube.Observation, image, action string, change bool) error {
	if run.State == "superseded" {
		if action == "observe" {
			return nil
		}
		return fault.Conflict
	}
	rolling := slices.Contains([]string{"rollback_pending", "rolling_back", "rollback_failed", "restored"}, run.State)
	if action == "deploy" && rolling {
		return fault.Conflict
	}
	if action == "rollback" && !rolling {
		if live.Marker != run.ID || live.Image != image {
			return projectkube.ErrOwnership
		}
		run.State = "rollback_pending"
		return nil
	}
	desired, marker, before, prior := image, run.ID, run.Previous, run.PreviousMarker
	if rolling {
		desired, marker, before, prior = run.Previous, run.RollbackMarker, image, run.ID
	}
	if live.Marker != marker || live.Image != desired {
		pending := run.State == "prepared" || run.State == "rollback_pending"
		if !pending || live.Marker != prior || live.Image != before {
			if action == "observe" {
				run.State = "superseded"
				return nil
			}
			return projectkube.ErrOwnership
		}
		if action == "observe" || !change {
			return nil
		}
		var e error
		live, e = c.Change(ctx, live, desired, marker)
		if e != nil {
			return e
		}
	}
	if rolling {
		run.State = "rolling_back"
		if live.Failed {
			run.State = "rollback_failed"
		} else if live.Ready {
			run.State = "restored"
		}
	} else {
		run.State = "progressing"
		if live.Failed {
			run.State = "failed"
		} else if live.Ready {
			run.State = "ready"
		}
	}
	return nil
}
