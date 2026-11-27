package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strconv"
	"time"
)

// Never embed ProbeRun or Receipt: they contain authenticated runner bindings.
type projectProbeView struct {
	ID                 string                       `json:"id"`
	PlanID             string                       `json:"planId"`
	SnapshotSHA256     string                       `json:"snapshotSha256"`
	State              projectrunner.State          `json:"state"`
	Reason             string                       `json:"reason"`
	CreatedAt          time.Time                    `json:"createdAt"`
	QueueUntil         time.Time                    `json:"queueUntil"`
	StartedAt          *time.Time                   `json:"startedAt"`
	Deadline           *time.Time                   `json:"deadline"`
	EndedAt            *time.Time                   `json:"endedAt"`
	Asset              *projectTargetAsset          `json:"asset"`
	Evidence           *projectrunner.ProbeEvidence `json:"evidence"`
	FailureCode        string                       `json:"failureCode,omitempty"`
	Redacted           bool                         `json:"redacted"`
	CanStart           bool                         `json:"canStart"`
	CanCancel          bool                         `json:"canCancel"`
	CanReconcile       bool                         `json:"canReconcile"`
	ReconciledAt       *time.Time                   `json:"reconciledAt"`
	ReconciledByMe     bool                         `json:"reconciledByMe"`
	ReconciliationNote string                       `json:"reconciliationNote,omitempty"`
}

type projectProbeDetailView struct {
	projectProbeView
	Events []projectrelease.ProbeEvent `json:"events"`
}

func (a *App) projectProbeViews(ctx context.Context, user *identity.User, ip string, history projectrelease.ProbeHistory) ([]projectProbeView, error) {
	out := []projectProbeView{}
	cache := map[string]*projectTargetAsset{}
	for _, r := range history.Items {
		asset, seen := cache[r.AssetID]
		if !seen {
			value, err := a.projectTargetAsset(ctx, user, r.AssetID, ip)
			if err != nil && !errors.Is(err, fault.Denied) {
				return nil, err
			}
			if err == nil {
				safe := targetAsset(value)
				asset = &safe
			}
			cache[r.AssetID] = asset
		}
		v := projectProbeView{ID: r.ID, PlanID: r.PlanID, SnapshotSHA256: r.SnapshotSHA256, State: r.State, Reason: r.Reason, CreatedAt: r.CreatedAt, QueueUntil: r.QueueUntil, StartedAt: r.StartedAt, Deadline: r.Deadline, EndedAt: r.EndedAt, Asset: asset, Redacted: asset == nil,
			CanStart:     history.CanCreate && r.ActorID == user.ID && asset != nil && r.State == projectrunner.Queued && history.Now.Before(r.QueueUntil),
			CanCancel:    history.CanCancel && (r.State == projectrunner.Queued || r.State == projectrunner.Running),
			CanReconcile: history.CanCancel && asset != nil && r.State == projectrunner.Unknown && r.ReconciledAt == nil && r.Deadline != nil && !history.Now.Before(*r.Deadline),
			ReconciledAt: r.ReconciledAt}
		if asset != nil && r.ReconciledAt != nil {
			v.ReconciliationNote = r.ReconciliationNote
			v.ReconciledByMe = r.ReconciledBy == user.ID
		}
		if asset != nil && r.Receipt != nil {
			v.Evidence = r.Receipt.Evidence
			v.FailureCode = r.Receipt.FailureCode
		}
		out = append(out, v)
	}
	return out, nil
}

func (a *App) routesProjectProbes(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	s := a.projectProbeStore()
	path := "/api/projects/{id}/plans/{planId}/probe-runs"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, err = strconv.Atoi(raw)
			if err != nil {
				return fault.Invalid
			}
		}
		var history projectrelease.ProbeHistory
		var views []projectProbeView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = s.History(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"), page)
			if e != nil {
				return e
			}
			views, e = a.projectProbeViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"items": views, "total": history.Total, "pageSize": projectrelease.ProbeHistoryPageSize, "canCreate": history.CanCreate, "maxCount": projectrelease.MaxProbeRuns})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			IdempotencyKey string `json:"idempotencyKey"`
			SnapshotSHA256 string `json:"snapshotSha256"`
			AssetID        string `json:"assetId"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		run, err := s.Enqueue(r.Context(), u.ID, r.PathValue("id"), r.PathValue("planId"), projectrelease.ProbeRunInput{IdempotencyKey: in.IdempotencyKey, SnapshotSHA256: in.SnapshotSHA256, AssetID: in.AssetID}, a.projectProbeAuthorization(sourceIP(r)))
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": run.ID})
		return nil
	})
	base := "/api/projects/{id}/probe-runs/{runId}"
	h("POST "+base+"/reconcile", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		if _, err := a.require(r, "project.manage"); err != nil {
			return err
		}
		var in struct {
			backupProof
			projectrelease.ProbeReconciliationInput
		}
		if err := decode(w, r, &in); err != nil {
			return err
		}
		err := a.withPasswordProof(r, in.backupProof, "project.manage", func(ctx context.Context, u *identity.User) error {
			store := a.projectProbeStoreWithAudit(requestID(r), sourceIP(r))
			return store.ReconcileTx(ctx, u.ID, r.PathValue("id"), r.PathValue("runId"), in.ProbeReconciliationInput, a.projectProbeAuthorization(sourceIP(r)))
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	h("GET "+base, func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var views []projectProbeView
		var events []projectrelease.ProbeEvent
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			history, e := s.Inspect(ctx, u.ID, r.PathValue("id"), r.PathValue("runId"))
			if e != nil {
				return e
			}
			events = history.Events
			views, e = a.projectProbeViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, projectProbeDetailView{projectProbeView: views[0], Events: events})
		return nil
	})
	for _, action := range []string{"start", "cancel"} {
		h("POST "+base+"/"+action, func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Cache-Control", "no-store")
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in struct{}
			if err = decode(w, r, &in); err != nil {
				return err
			}
			if action == "cancel" {
				err = s.Cancel(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"))
			} else {
				release, ok := a.tryHeavy()
				if !ok {
					return problem(429, "probe_busy", "探测请求繁忙，请稍后重试")
				}
				defer release()
				ctx, done := context.WithTimeout(r.Context(), 15*time.Second)
				defer done()
				err = a.runProjectProbe(ctx, u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r))
			}
			if err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		})
	}
}
