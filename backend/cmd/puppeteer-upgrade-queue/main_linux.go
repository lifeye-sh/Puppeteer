//go:build linux

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"puppeteer/backend/internal/platform/systemupdate"
)

func main() {
	dir := flag.String("dir", "/opt/puppeteer", "受管安装目录")
	cancel := flag.Bool("cancel-queued", false, "确认取消尚未启动的指定升级任务")
	task := flag.String("task", "", "只读检查显示的任务 ID")
	target := flag.String("target", "", "待取消任务的目标版本")
	flag.Parse()
	if flag.NArg() != 0 || (!*cancel && (*task != "" || *target != "")) {
		flag.Usage()
		os.Exit(2)
	}
	var result systemupdate.QueuedUpgradeSummary
	var err error
	if *cancel {
		result, err = systemupdate.CancelQueuedUpgrade(*dir, *task, *target)
	} else {
		result, err = systemupdate.InspectQueuedUpgrade(*dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
