//go:build linux

package systemupdate

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// QueuedUpgradeSummary is safe to print. It deliberately excludes the signed
// envelope, the actor, and the progress credential.
type QueuedUpgradeSummary struct {
	Task   string `json:"task"`
	Source string `json:"source"`
	Target string `json:"target"`
	Stage  string `json:"stage"`
}

func InspectQueuedUpgrade(root string) (QueuedUpgradeSummary, error) {
	return manualUpgradeQueue(root, "", "", TrustedKeys())
}

func CancelQueuedUpgrade(root, task, target string) (QueuedUpgradeSummary, error) {
	if !upgradeID.MatchString(task) || !versionPattern.MatchString(target) {
		return QueuedUpgradeSummary{}, errors.New("取消需要明确的任务 ID 和目标版本")
	}
	return manualUpgradeQueue(root, task, target, TrustedKeys())
}

func protectedQueuePath(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 || info.IsDir() != directory ||
		(!directory && (!info.Mode().IsRegular() || st.Nlink != 1)) {
		return fmt.Errorf("安装目录内有不受保护的路径: %s", path)
	}
	return nil
}

func verifyQueueInstallation(root string) error {
	if os.Geteuid() != 0 || !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" {
		return errors.New("需要 root 和规范的安装目录绝对路径")
	}
	for dir := root; dir != "/"; dir = filepath.Dir(dir) {
		// A root-owned sticky /tmp cannot be used to replace a root-owned child.
		if dir == "/tmp" {
			st, err := os.Lstat(dir)
			if err == nil && st.IsDir() && st.Mode()&os.ModeSticky != 0 && st.Sys().(*syscall.Stat_t).Uid == 0 {
				continue
			}
		}
		if err := protectedQueuePath(dir, true); err != nil {
			return err
		}
	}
	for _, sub := range []string{"config", "config/deployd-run", "config/upgrade-state"} {
		if err := protectedQueuePath(filepath.Join(root, sub), true); err != nil {
			return err
		}
	}
	for _, sub := range []string{"config/deployd.json", "compose-managed.json", ".upgrade.lock"} {
		if err := protectedQueuePath(filepath.Join(root, sub), false); err != nil {
			return err
		}
	}
	var cfg struct {
		Executor struct {
			Directory string
			Files     []string
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "config/deployd.json"))
	if err != nil || json.Unmarshal(raw, &cfg) != nil || cfg.Executor.Directory != root ||
		len(cfg.Executor.Files) != 1 || cfg.Executor.Files[0] != filepath.Join(root, "compose-managed.json") {
		return errors.New("安装目录与受管执行器配置不一致")
	}
	return nil
}

func manualUpgradeQueue(root, task, target string, keys map[string]ed25519.PublicKey) (QueuedUpgradeSummary, error) {
	var summary QueuedUpgradeSummary
	if err := verifyQueueInstallation(root); err != nil {
		return summary, err
	}
	// This is the same lifetime lock used by the original runner and upgrade.sh.
	// If an already-launched runner acquires it after cancellation, it reopens
	// the terminal journal and exits before performing any upgrade operation.
	unlock, err := LockTransaction(root)
	if err != nil {
		return summary, err
	}
	defer unlock()
	state := filepath.Join(root, "config/upgrade-state")
	if err := protectedQueuePath(filepath.Join(state, "upgrade.json"), false); err != nil {
		return summary, err
	}
	tx, err := OpenTransaction(state, keys)
	if err != nil {
		return summary, err
	}
	j := tx.View()
	p := j.Plan
	if task != "" && (task != p.ID || target != p.Target) {
		return summary, errors.New("当前任务 ID 或目标已变化，请重新检查")
	}
	if j.Stage != "queued" || len(j.Events) != 1 || j.Events[0].Stage != "queued" || j.Reason != "" ||
		j.Started.IsZero() || !j.Updated.Equal(j.Events[0].At) || j.Started.After(j.Updated) {
		return summary, errors.New("任务已经离开初始排队状态，不能以此工具取消")
	}
	if p.PrepareOnly || p.AutomationRevision != 0 || p.StartBefore != nil || p.AllowSchemaChange {
		return summary, errors.New("此工具只接受管理员手动提交的完整升级任务")
	}
	// Check the release signature at submission time. Expiry since then does
	// not authorize an upgrade, but need not strand an unstarted cancellation.
	if _, _, _, err := trustedTarget(p, keys, j.Started, 0, ""); err != nil {
		return summary, err
	}
	for _, path := range []string{filepath.Join(root, "config/deployd-run/upgrade-hold"), filepath.Join(state, p.ID+".json")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return summary, fmt.Errorf("检测到冻结标记、既有归档或无法核验路径: %s", path)
		}
	}
	job := filepath.Join(state, p.ID)
	if err := protectedQueuePath(job, true); err != nil {
		return summary, err
	}
	entries, err := os.ReadDir(job)
	if err != nil || len(entries) != 3 {
		return summary, errors.New("任务目录不符合启动前布局，可能已有准备、停写或备份记录")
	}
	for _, name := range []string{"runner", "runner.sha256", "progress-token"} {
		if err := protectedQueuePath(filepath.Join(job, name), false); err != nil {
			return summary, err
		}
	}
	if task != "" {
		if err := tx.stage("failed", "管理员已取消尚未开始的排队升级，转为手动升级"); err != nil {
			return summary, err
		}
	}
	return QueuedUpgradeSummary{Task: p.ID, Source: p.Source, Target: p.Target, Stage: tx.View().Stage}, nil
}
