//go:build linux

package hostupgrade

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func upgradeUnitCommand(ctx context.Context, unit string, command string, args ...string) *exec.Cmd {
	options := []string{
		"--collect", "--unit=" + unit,
		"--property=Restart=on-failure", "--property=RestartSec=3",
		"--property=TimeoutStopSec=900", "--property=UMask=0077",
		command,
	}
	return exec.CommandContext(ctx, "systemd-run", append(options, args...)...)
}

func probeUpgradeRuntime(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	var problems []string
	python := exec.CommandContext(ctx, "python3", "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 9) else 1)")
	if err := python.Run(); err != nil {
		problems = append(problems, "宿主机需要可运行的 Python 3.9 或更高版本")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("宿主机升级环境检查未完成，请重试：%w", err)
	}

	// Exercise the same transient properties as the upgrade runner. The CLI
	// may accept --collect even when the host rejects one of the properties.
	unit := "puppeteer-launch-check-" + rand.Text() + ".service"
	if err := upgradeUnitCommand(ctx, unit, "/bin/true").Run(); err != nil {
		problems = append(problems, "宿主机 systemd 无法按升级所需参数启动独立服务")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("宿主机升级环境检查未完成，请重试：%w", err)
	}
	if len(problems) != 0 {
		return errors.New(strings.Join(problems, "。") + "。请使用受管手动升级脚本")
	}
	return nil
}
