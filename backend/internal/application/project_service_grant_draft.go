package application

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

// The Origin exemption is shared with the handler. A browser carrying an
// allowed Origin or a cookie still cannot enter this OAuth-only endpoint.
func nativeProjectServiceGrantDraft(r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Authorization")) != 1 {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/project-service-grants/")
	id, suffix := strings.CutSuffix(path, "/drafts")
	_, err := nativeBearer(r)
	return ok && suffix && canonicalHookID(id) && err == nil
}

func (a *App) projectServiceGrantDraft(w http.ResponseWriter, r *http.Request) error {
	if a.config.ProjectReleaseDisabled || !nativeProjectServiceGrantDraft(r) {
		return fault.Denied
	}
	var raw json.RawMessage
	if err := decode(w, r, &raw); err != nil {
		return err
	}
	// Accept whitespace, while retaining the exact field and rejecting duplicate
	// keys, caller-selected targets, or ambiguous idempotency identifiers.
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return fault.Invalid
	}
	field, prefix := strings.CutPrefix(compact.String(), `{"idempotencyKey":"`)
	key, suffix := strings.CutSuffix(field, `"}`)
	if !prefix || !suffix || !canonicalHookID(key) {
		return fault.Invalid
	}
	bearer, _ := nativeBearer(r)
	grantID := r.PathValue("grantId")
	invalid := problem(401, "invalid_token", "需要有效的 OAuth 服务令牌")
	// Authenticate before acquiring a project lock. The second check below
	// covers waiting for that lock and keeps revocation serialized with commit.
	serviceClient := func(ctx context.Context, clientID string) (string, error) {
		g, _, err := a.identity.OAuthToken(ctx, bearer, "access", clientID, false)
		if err != nil || g.UserID != "" || len(g.Scopes) != 1 || g.Scopes[0] != "service" {
			return "", invalid
		}
		if _, _, err = a.identity.ValidateOAuthGrant(ctx, g); err != nil {
			return "", invalid
		}
		return g.ClientID, nil
	}
	var clientID string
	err := a.db.Within(r.Context(), func(ctx context.Context) error {
		var e error
		clientID, e = serviceClient(ctx, "")
		return e
	})
	if err != nil {
		return err
	}
	service := projectrelease.New(a.db)
	var out projectrelease.PromotionDraftReceipt
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		grant, e := service.LockPlanServiceGrant(ctx, grantID, clientID)
		if e != nil {
			return e
		}
		if _, e = serviceClient(ctx, clientID); e != nil {
			return e
		}
		subject, e := a.identity.Subject(ctx, grant.ActorID)
		if e != nil {
			return e
		}
		if !subject.Enabled {
			return fault.Denied
		}
		if e = a.allowed(ctx, &subject.User, "project.manage"); e != nil {
			return e
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		out, e = service.DeliverPlanServiceGrant(ctx, grant, key, a.promotionAssetAccess(&subject.User, sourceIP(r)))
		if e != nil {
			return promotionProblem(e)
		}
		if out.Replayed {
			return nil
		}
		return a.audit.Detail(ctx, grant.ActorID, "project.plan_service_grants.delivered", requestID(r), sourceIP(r), map[string]string{
			"projectId": grant.ProjectID, "grantId": grant.ID, "clientId": grant.ClientID, "delegatorId": grant.ActorID,
			"idempotencyKey": key, "sourcePlanId": grant.SourcePlanID, "unitId": grant.UnitID, "planId": out.PlanID,
		})
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
