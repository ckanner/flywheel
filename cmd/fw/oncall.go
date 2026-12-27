package main

import (
	"errors"
	"fmt"

	"github.com/ckanner/flywheel/internal/channel"
)

func onCallEntry(args []string) error {
	if len(args) != 0 {
		return errors.New("用法 fw oncall")
	}
	refs, e := channel.LocalOnCall().Issues()
	if e != nil {
		return e
	}
	if len(refs) == 0 {
		fmt.Println("本机值班快照里没有已完成并关联 GitHub issue 的告警。")
		return nil
	}
	for _, r := range refs {
		fmt.Println(r.Key, r.URL)
	}
	fmt.Println("用 fw start 任务号 --repo 仓库 --oncall 编号 开始只读调查。")
	return nil
}
