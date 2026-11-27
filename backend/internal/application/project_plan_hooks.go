package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

func canonicalHookID(id string) bool {
	return projectrelease.ValidID(id) && strings.ToLower(id) == id
}

// Called both by the outer Origin check and by the machine endpoint itself.
func nativeProjectPlanWebhook(r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" ||
		len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Authorization")) != 0 {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/project-hooks/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(path, "/deliver")
	return ok && canonicalHookID(id)
}

func promotionProblem(err error) error {
	if errors.Is(err, projectrelease.ErrPromotionUnverified) {
		return problem(409, "promotion_unverified", "请核对源计划的制品、配置及全部目标当前修订的成功回执。")
	}
	return artifactPlatformProblem(err)
}

func (a *App) promotionAssetAccess(user *identity.User, ip string) func(context.Context, string) error {
	return func(ctx context.Context, id string) error {
		_, err := a.projectTargetAsset(ctx, user, id, ip)
		return err
	}
}

func (a *App) routesProjectPlanWebhooks(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plan-webhooks"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.PlanWebhooks
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.PlanWebhooks(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.PlanWebhookInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var out projectrelease.PlanWebhook
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.CreatePlanWebhook(ctx, user.ID, r.PathValue("id"), in, a.config.VaultKey, a.promotionAssetAccess(user, sourceIP(r)))
			if e != nil {
				return promotionProblem(e)
			}
			return a.audit.Detail(ctx, user.ID, "project.plan_webhooks.created", requestID(r), sourceIP(r), map[string]string{
				"projectId": out.ProjectID, "hookId": out.ID, "unitId": out.UnitID, "sourcePlanId": out.SourcePlanID,
				"secretId": out.SecretID, "secretVersion": strconv.FormatInt(out.SecretVersion, 10),
			})
		})
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})
	h("POST "+path+"/{hookId}/disable", func(w http.ResponseWriter, r *http.Request) error {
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
		var out projectrelease.PlanWebhook
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.DisablePlanWebhook(ctx, user.ID, r.PathValue("id"), r.PathValue("hookId"), in.Version)
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.plan_webhooks.disabled", requestID(r), sourceIP(r), map[string]string{"projectId": out.ProjectID, "hookId": out.ID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})
	h("POST /api/project-hooks/{hookId}/deliver", a.projectPlanWebhookDelivery)
}

func (a *App) projectPlanWebhookDelivery(w http.ResponseWriter, r *http.Request) error {
	if a.config.ProjectReleaseDisabled || !nativeProjectPlanWebhook(r) {
		return fault.Denied
	}
	hookID := r.PathValue("hookId")
	deliveryID := r.Header.Get("X-NT-Delivery")
	timestamp := r.Header.Get("X-NT-Timestamp")
	signature := r.Header.Get("X-NT-Signature")
	for _, header := range []string{"X-NT-Delivery", "X-NT-Timestamp", "X-NT-Signature"} {
		if len(r.Header.Values(header)) != 1 {
			return fault.Denied
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	now := time.Now().Unix()
	if err != nil || strconv.FormatInt(seconds, 10) != timestamp || seconds < now-300 || seconds > now+300 || !canonicalHookID(deliveryID) {
		return fault.Denied
	}
	sig, ok := strings.CutPrefix(signature, "sha256=")
	if !ok || len(sig) != sha256.Size*2 || strings.ToLower(sig) != sig {
		return fault.Denied
	}
	tag, err := hex.DecodeString(sig)
	if err != nil {
		return fault.Denied
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return fault.Invalid
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return problem(413, "body_too_large", "投递内容超过上限")
		}
		return fault.Invalid
	}
	signed := append([]byte("pdr-plan-v1\n"+hookID+"\n"+deliveryID+"\n"+timestamp+"\n"), body...)
	service := projectrelease.New(a.db)
	hook, err := service.AuthenticatePlanWebhook(r.Context(), hookID, signed, tag, a.config.VaultKey)
	if err != nil {
		return err
	}
	// Compaction allows JSON whitespace while rejecting duplicate fields, case
	// aliases and caller-selected source, destination or execution parameters.
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil || compact.String() != `{"event":"promote"}` {
		return fault.Invalid
	}
	bodyHash := sha256.Sum256(body)
	var out projectrelease.PlanWebhookResult
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		locked, e := service.LockPlanWebhook(ctx, hook)
		if e != nil {
			return e
		}
		subject, e := a.identity.Subject(ctx, locked.ActorID)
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
		out, e = service.DeliverPlanWebhook(ctx, locked, deliveryID, hex.EncodeToString(bodyHash[:]), a.promotionAssetAccess(&subject.User, sourceIP(r)))
		if e != nil {
			return promotionProblem(e)
		}
		if out.Replayed {
			return nil
		}
		return a.audit.Detail(ctx, hook.ActorID, "project.plan_webhooks.delivered", requestID(r), sourceIP(r), map[string]string{
			"projectId": hook.ProjectID, "hookId": hook.ID, "deliveryId": deliveryID, "sourcePlanId": hook.SourcePlanID, "unitId": hook.UnitID, "planId": out.PlanID,
		})
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
