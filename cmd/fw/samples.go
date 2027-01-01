package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/task"
)

func samplesEntry(a []string, in io.Reader) error {
	if len(a) != 1 || a[0] != "import" {
		return errors.New("用法 fw samples import < 题集.json")
	}
	task.Init("ctl", "samples")
	b, e := io.ReadAll(io.LimitReader(in, evidence.SetLimit+1))
	if e != nil {
		return errors.New("题集读取不完整")
	}
	g, e := flow.ImportSet(task.Home, b)
	if e != nil {
		return e
	}
	_, e = fmt.Fprintln(os.Stdout, string(task.JSON(g)))
	return e
}
