package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/task"
)

func projectSetup(a []string) error {
	f := flag.NewFlagSet("fw project", flag.ContinueOnError)
	root := f.String("repo", ".", "仓库")
	apply := f.String("apply", "", "提交绑定的确认码")
	asJSON := f.Bool("json", false, "输出 JSON")
	if e := f.Parse(a); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("用法 fw project [--repo 仓库] [--json] [--apply 确认码]")
	}
	task.Init("ctl", "setup")
	v, e := flow.Configure(context.Background(), task.Home, *root, *apply)
	if e != nil {
		return e
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	fmt.Printf("%s\n%s", v.Path, v.Content)
	if v.Preview != "" {
		if len(v.Commands) > 0 {
			fmt.Printf("\n确认后写入  fw project --repo %s --apply %s\n", task.ShellArg(v.Root), v.Preview)
		} else {
			fmt.Println("\n未发现可用的检查，请用 --project 指定配置。")
		}
	}
	return nil
}
