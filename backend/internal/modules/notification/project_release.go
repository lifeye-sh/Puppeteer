package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
)

func ProjectReleaseEvent(event string) bool {
	switch event {
	case "project.release.succeeded", "project.release.failed", "project.release.unknown", "project.release.cancelled", "project.release.attention", "project.release.rolled_back":
		return true
	}
	return false
}

// EnqueueProjectRelease joins the release transaction. Payloads contain only
// opaque run identifiers and a bounded state, never asset/configuration/log data.
func (s *Service) EnqueueProjectRelease(ctx context.Context, kind, run, user, state string) error {
	if !s.db.InTransaction(ctx) || !ProjectReleaseEvent("project.release."+state) {
		return fault.Invalid
	}
	for _, id := range []string{run, user} {
		v, e := uuid.Parse(id)
		if e != nil || v == uuid.Nil {
			return fault.Invalid
		}
	}
	var file, service, windows any
	switch kind {
	case "files":
		file = run
	case "systemd":
		service = run
	case "windows-service":
		windows = run
	default:
		return fault.Invalid
	}
	label := map[string]string{"succeeded": "发布成功", "failed": "发布失败，请核对恢复结果", "unknown": "执行结果未知，需要核实", "cancelled": "发布已取消", "attention": "恢复核验需要人工处理", "rolled_back": "健康检查失败，已复核上一个版本"}[state]
	payload, _ := json.Marshal(map[string]string{"title": "项目发布通知", "text": fmt.Sprintf("发布运行 %s：%s。请登录控制台查看当前状态。", run, label)})
	_, e := s.db.Exec(ctx, `INSERT INTO notification_events(event_key,event_type,project_file_run_id,project_service_run_id,project_windows_run_id,actor_id,payload) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(event_key) DO NOTHING`, "project-release:"+kind+":"+run+":"+state, "project.release."+state, file, service, windows, user, payload)
	return e
}
