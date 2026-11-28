package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	traffic "puppeteer/backend/internal/platform/projecttraffic"
)

type trafficRoute struct {
	ID        string           `json:"id"`
	State     string           `json:"state"`
	Reason    string           `json:"reason"`
	Version   int64            `json:"version"`
	Weight    int              `json:"weight"`
	Report    traffic.Report   `json:"report"`
	Seen      *time.Time       `json:"seenAt"`
	Since     *time.Time       `json:"appliedAt"`
	Policy    traffic.Policy   `json:"policy"`
	Blue      string           `json:"blueAssetId"`
	Green     string           `json:"greenAssetId"`
	Gate      bool             `json:"gateOpen"`
	Fresh     bool             `json:"fresh"`
	Installed bool             `json:"installed"`
	History   []trafficHistory `json:"history,omitempty"`
}
type trafficHistory struct {
	Action string    `json:"action"`
	Reason string    `json:"reason"`
	Weight int       `json:"weight"`
	At     time.Time `json:"createdAt"`
}
type trafficSync struct {
	Report        traffic.Report `json:"report"`
	Blue          string         `json:"blueAssetId"`
	Green         string         `json:"greenAssetId"`
	Snapshot      string         `json:"snapshotSha256"`
	BlueArtifact  string         `json:"blueArtifact"`
	GreenArtifact string         `json:"greenArtifact"`
}

func trafficBindings() ([]traffic.Binding, error) {
	return traffic.Bindings(os.Getenv("NT_RELEASE_TRAFFIC_ROUTES_FILE"))
}

func (a *App) trafficRoute(ctx context.Context, b traffic.Binding, lock bool) (trafficRoute, error) {
	r := trafficRoute{ID: b.ID, Policy: b.Policy, Blue: b.Blue, Green: b.Green, State: "offline"}
	q := "SELECT state,reason,version,weight,report,observed_at,applied_at,binding_digest FROM release_traffic_routes WHERE id=$1"
	if lock {
		q += " FOR UPDATE"
	}
	var raw []byte
	var binding string
	err := a.db.Row(ctx, q, b.ID).Scan(&r.State, &r.Reason, &r.Version, &r.Weight, &raw, &r.Seen, &r.Since, &binding)
	if errors.Is(err, pgx.ErrNoRows) && !lock {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if b.Digest() != binding {
		return r, fault.Conflict
	}
	if err = json.Unmarshal(raw, &r.Report); err != nil {
		return r, err
	}
	now := time.Now()
	r.Fresh = r.Seen != nil && now.Sub(*r.Seen) < traffic.Lease
	if r.Fresh && r.Since != nil && r.Report.Version == r.Version && r.Report.Weight == r.Weight {
		r.Gate = b.Policy.Gate(r.Report, now.Sub(*r.Since))
	}
	return r, nil
}

// Both routes must still be serving the observed artifact from an installed,
// unreserved run in this unit. Green must belong to the selected frozen plan.
func (a *App) trafficInstalled(ctx context.Context, b traffic.Binding, blueArtifact, greenArtifact string) (bool, error) {
	var ready bool
	e := a.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_plans target
 JOIN release_rollout_run_evidence g ON (g.project_id,g.plan_id,g.asset_id)=(target.project_id,target.id,$3)
 JOIN release_rollout_run_evidence old ON (old.project_id,old.unit_id,old.asset_id)=(target.project_id,target.unit_id,$4)
 JOIN release_plans prior ON prior.id=old.plan_id
 WHERE target.project_id=$1 AND target.id=$2 AND target.snapshot_sha256=$5 AND old.installed AND old.reservation IS NULL
 AND g.installed AND g.reservation IS NULL AND target.snapshot#>>'{artifact,sha256}'=$6 AND prior.snapshot#>>'{artifact,sha256}'=$7)`, b.Project, b.Plan, b.Green, b.Blue, b.Snapshot, greenArtifact, blueArtifact).Scan(&ready)
	return ready, e
}
func (a *App) trafficEvent(ctx context.Context, r trafficRoute, action, actor string) error {
	raw, err := json.Marshal(r.Report)
	if err != nil {
		return err
	}
	_, err = a.db.Exec(ctx, `INSERT INTO release_traffic_events(route_id,actor_id,version,action,weight,evidence,reason) VALUES($1,NULLIF($2,'')::uuid,$3,$4,$5,$6,$7)`, r.ID, actor, r.Version, action, r.Weight, raw, r.Reason)
	return err
}
func (a *App) trafficChange(ctx context.Context, r *trafficRoute, state string, weight int, reason, action, actor string) error {
	r.Version++
	r.State = state
	r.Weight = weight
	r.Reason = reason
	r.Gate = false
	if _, err := a.db.Exec(ctx, `UPDATE release_traffic_routes SET version=$2,state=$3,weight=$4,reason=$5 WHERE id=$1`, r.ID, r.Version, state, weight, reason); err != nil {
		return err
	}
	return a.trafficEvent(ctx, *r, action, actor)
}
func (a *App) routesProjectTraffic(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	h("POST /api/release-traffic/{routeId}/sync", a.syncTrafficRouter)
	path := "/api/projects/{id}/plans/{planId}/traffic"
	svc := projectrelease.New(a.db)
	for _, method := range []string{"GET", "POST"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			project, planID := r.PathValue("id"), r.PathValue("planId")
			var in struct {
				RouteID  string `json:"routeId"`
				Version  int64  `json:"version"`
				Action   string `json:"action"`
				Weight   int    `json:"weight"`
				ReviewID string `json:"reviewId"`
			}
			if r.Method == "POST" {
				if err = decode(w, r, &in); err != nil {
					return err
				}
			}
			bindings, err := trafficBindings()
			if err != nil {
				return err
			}
			items := []trafficRoute{}
			canChange := false
			matched := false
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				plan, e := svc.ReleasePlan(ctx, user.ID, project, planID)
				if e != nil {
					return e
				}
				access, e := svc.EnvironmentAccess(ctx, user.ID, project, plan.Snapshot.Environment.ID)
				if e != nil {
					return e
				}
				canChange = access.Deploy
				authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
				for _, b := range bindings {
					if b.Project != project || b.Plan != planID || b.Snapshot != plan.SnapshotSHA256 || (r.Method == "POST" && b.ID != in.RouteID) {
						continue
					}
					if e = authorize(ctx, user.ID, b.Blue); e != nil {
						return e
					}
					if e = authorize(ctx, user.ID, b.Green); e != nil {
						return e
					}
					item, e := a.trafficRoute(ctx, b, r.Method == "POST")
					if e != nil {
						return e
					}
					if item.Version != 0 {
						var blueSHA, greenSHA string
						if e = a.db.Row(ctx, "SELECT blue_artifact,green_artifact FROM release_traffic_routes WHERE id=$1", b.ID).Scan(&blueSHA, &greenSHA); e != nil {
							return e
						}
						if item.Installed, e = a.trafficInstalled(ctx, b, blueSHA, greenSHA); e != nil {
							return e
						}
						item.Gate = item.Gate && item.Installed
					}
					if r.Method == "POST" {
						if !canChange {
							return fault.Denied
						}
						if in.Version != item.Version {
							return fault.Conflict
						}
						if in.Action == "rollback" {
							if item.Weight == 0 {
								return fault.Conflict
							}
							e = a.trafficChange(ctx, &item, "rolled_back", 0, "operator", "rollback", user.ID)
						} else {
							if e = svc.ValidatePlanReview(ctx, user.ID, project, planID, in.ReviewID, authorize); e != nil {
								return e
							}
							if !item.Gate {
								return problem(409, "traffic_gate", "须等待路由器就绪、部署回执和指标达标。")
							}
							switch in.Action {
							case "shift":
								if in.Weight <= item.Weight || in.Weight > 100 {
									return fault.Invalid
								}
								e = a.trafficChange(ctx, &item, "observing", in.Weight, "", "shift", user.ID)
							case "finish":
								if item.Weight != 100 || item.State != "observing" {
									return fault.Conflict
								}
								e = a.trafficChange(ctx, &item, "live", 100, "", "finish", user.ID)
							default:
								return fault.Invalid
							}
						}
						if e != nil {
							return e
						}
						if in.Action != "rollback" {
							_, e = a.db.Exec(ctx, "UPDATE release_traffic_routes SET requester_id=$2,review_id=NULLIF($3,'')::uuid,request_ip=$4 WHERE id=$1", b.ID, user.ID, in.ReviewID, sourceIP(r))
							if e != nil {
								return e
							}
						}
						if e = a.audit.Detail(ctx, user.ID, "project.traffic."+in.Action, requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": planID, "routeId": b.ID}); e != nil {
							return e
						}
					}
					matched = true
					if r.Method == "GET" && item.Version > 0 {
						rows, e := a.db.Rows(ctx, "SELECT action,reason,weight,created_at FROM release_traffic_events WHERE route_id=$1 ORDER BY version DESC LIMIT 20", b.ID)
						if e != nil {
							return e
						}
						for rows.Next() {
							var ev trafficHistory
							if e = rows.Scan(&ev.Action, &ev.Reason, &ev.Weight, &ev.At); e != nil {
								rows.Close()
								return e
							}
							item.History = append(item.History, ev)
						}
						rows.Close()
						if e = rows.Err(); e != nil {
							return e
						}
					}
					items = append(items, item)
				}
				if r.Method == "POST" && !matched {
					return fault.Invalid
				}
				return nil
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"items": items, "canChange": canChange})
			return nil
		})
	}
}

func (a *App) syncTrafficRouter(w http.ResponseWriter, r *http.Request) error {
	if a.config.ProjectReleaseDisabled {
		return fault.Denied
	}
	bindings, err := trafficBindings()
	if err != nil {
		return err
	}
	var b traffic.Binding
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return fault.Denied
	}
	for _, candidate := range bindings {
		if candidate.ID == r.PathValue("routeId") && candidate.Auth(token) {
			b = candidate
			break
		}
	}
	if b.ID == "" {
		return fault.Denied
	}
	var in trafficSync
	if err = decode(w, r, &in); err != nil {
		return err
	}
	x := in.Report
	if !x.Valid() || in.Blue != b.Blue || in.Green != b.Green || in.Snapshot != b.Snapshot || len(in.BlueArtifact) != 64 || len(in.GreenArtifact) != 64 {
		return fault.Invalid
	}
	var cmd traffic.Command
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		_, e := a.db.Exec(ctx, `INSERT INTO release_traffic_routes(id,project_id,plan_id,blue_asset_id,green_asset_id,binding_digest,blue_artifact,green_artifact)
 SELECT $1,p.project_id,p.id,$4,$5,$6,$7,$8 FROM release_plans p WHERE p.id=$3 AND p.project_id=$2 AND p.snapshot_sha256=$9 AND p.snapshot#>>'{artifact,sha256}'=$8 ON CONFLICT(id) DO NOTHING`, b.ID, b.Project, b.Plan, b.Blue, b.Green, b.Digest(), in.BlueArtifact, in.GreenArtifact, b.Snapshot)
		if e != nil {
			return e
		}
		item, e := a.trafficRoute(ctx, b, true)
		if e != nil {
			return e
		}
		var blue, green string
		if e = a.db.Row(ctx, "SELECT blue_artifact,green_artifact FROM release_traffic_routes WHERE id=$1", b.ID).Scan(&blue, &green); e != nil {
			return e
		}
		if blue != in.BlueArtifact || green != in.GreenArtifact {
			return fault.Conflict
		}
		prev := item.Report
		if x.Version > item.Version || x.Version == item.Version && x.Weight != item.Weight {
			return fault.Conflict
		}
		if prev.Instance == x.Instance && prev.Sequence >= x.Sequence || item.Fresh && prev.Instance != x.Instance {
			return fault.Conflict
		}
		item.Report = x
		if item.Weight > 0 {
			installed, e := a.trafficInstalled(ctx, b, blue, green)
			if e != nil {
				return e
			}
			reason := ""
			switch {
			case !item.Fresh:
				reason = "lease_expired"
			case !installed:
				reason = "deployment_changed"
			default:
				reason = b.Policy.Failure(x)
			}
			if reason == "" && (item.State == "observing" || x.Version != item.Version) {
				var actor, review, ip string
				if e = a.db.Row(ctx, "SELECT requester_id::text,COALESCE(review_id::text,''),request_ip FROM release_traffic_routes WHERE id=$1", b.ID).Scan(&actor, &review, &ip); e != nil {
					return e
				}
				auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip))
				if e = a.sourceActor(ctx, actor); e == nil {
					e = auth(ctx, actor, b.Blue)
				}
				if e == nil {
					e = projectrelease.New(a.db).ValidatePlanReview(ctx, actor, b.Project, b.Plan, review, auth)
				}
				if e != nil {
					reason = "authorization"
				}
			}
			if reason != "" {
				if e = a.trafficChange(ctx, &item, "rolled_back", 0, reason, "automatic_rollback", ""); e != nil {
					return e
				}
			}
		}
		raw, _ := json.Marshal(x)
		_, e = a.db.Exec(ctx, `UPDATE release_traffic_routes SET applied_at=CASE WHEN observed_at IS NULL OR instance_id IS DISTINCT FROM $2::uuid OR applied_version<>$3 OR NOT $6 OR observed_at<clock_timestamp()-interval '15 seconds' THEN clock_timestamp() ELSE applied_at END,
 applied_version=$3,instance_id=$2,sequence=$4,observed_at=clock_timestamp(),report=$5 WHERE id=$1`, b.ID, x.Instance, x.Version, x.Sequence, raw, x.Blue && x.Green)
		cmd = traffic.Command{Version: item.Version, Weight: item.Weight}
		return e
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, cmd)
	return nil
}
