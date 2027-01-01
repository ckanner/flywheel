package main

import (
	"errors"
	"fmt"

	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

func alertsEntry(args []string) error {
	task.Init("alerts", "channels")
	if len(args) > 1 || len(args) == 1 && args[0] != "status" && args[0] != "on" && args[0] != "off" {
		return errors.New("用法 fw alerts [status | on | off]")
	}
	if len(args) == 1 && args[0] != "status" {
		if e := sre.SetEnabled(task.Home, args[0] == "on"); e != nil {
			return e
		}
	}
	mode, e := sre.Status(task.Home)
	if e != nil {
		return e
	}
	if mode.Enabled() {
		fmt.Println("飞轮排障和告警处理已开启。自动接收还需要单独配置并启动 fw listen，请先执行 fw listen --check。")
	} else {
		fmt.Println("飞轮排障和告警处理已关闭。普通调查和只读 Issue 接续仍可使用。")
	}
	return nil
}
