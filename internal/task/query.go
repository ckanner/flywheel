package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

type query struct {
	Owner  Record
	Leader Record
}

// 先堵住子进程，调用者在登记之前退出也不会漏跑一条命令。
func gateQuery(c *exec.Cmd) (string, *os.File, *os.File, error) {
	if Role != "judge" && Role != "wake" && Role != "preview" {
		return "", nil, nil, nil
	}
	if c.Err != nil {
		return "", nil, nil, c.Err
	}
	Mk(Dir + "queries")
	id := Token()
	r, w, err := os.Pipe()
	if err != nil {
		return "", nil, nil, err
	}
	c.ExtraFiles = append([]*os.File{r}, c.ExtraFiles...)
	c.Path = Self
	c.Args = append([]string{Self, "query", id}, c.Args...)
	return Dir + "queries/" + id + ".json", r, w, nil
}

// 独占锁和创建一起生效。别人只会看到写好的一份，或作者已经不在的半份。
// 防进程被杀，不防掉电，无须等落盘。
func admitQuery(path string, leader Record, gate *os.File) error {
	Point("query")
	q := query{Owner: SelfRecord(), Leader: leader}
	f, err := OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL|unix.O_EXLOCK, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(JSON(q))
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, Unlink(path))
	}
	Point("query-go")
	if _, err = gate.Write([]byte{1}); err != nil {
		return errors.Join(err, Unlink(path))
	}
	return nil
}

// 下一任裁判负责把身份失效的组记进流水。父进程可以先收确定属于自己的组。
func SweepQueries(end time.Time, warn func(string)) error {
	paths, failed := List("queries")
	for _, path := range paths {
		if err := sweepQuery(path, end, warn); err != nil && !os.IsNotExist(err) {
			failed = errors.Join(failed, fmt.Errorf("%s：%w", path, err))
		}
	}
	return failed
}

func sweepQuery(path string, end time.Time, warn func(string)) error {
	f, err := OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_EXLOCK, 0)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return errors.New("异常的只读命令登记")
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil {
		return err
	}
	var q query
	if err = json.NewDecoder(bytes.NewReader(b)).Decode(&q); errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return Unlink(path)
	}
	if err = DecodeInput(b, &q); err != nil {
		return err
	}
	if q.Leader.PID <= 1 || q.Owner.PID <= 1 || q.Leader.Born <= 0 || q.Owner.Born <= 0 {
		return errors.New("缺少查询或调用者身份")
	}
	if q.Owner.Alive() {
		return nil
	}
	err = q.Leader.drainChecked(end)
	if errors.Is(err, errStaleGroup) {
		if warn == nil {
			return nil
		}
		warn(fmt.Sprintf("只读命令的旧组 %d 身份已变，没有发送信号", q.Leader.PID))
	} else if err != nil {
		return err
	}
	return Unlink(path)
}
