package task

import (
	"errors"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

// 正在轮询的裁判由外层再看。没有下一眼的进程仅重试读操作，不能重复发送、写入、删除。
var readUntil atomic.Pointer[time.Time]

// 裁判进入主循环后恢复单眼观察。后台任务有自己的期限，不修改这份进程级设置。
func PollReads() { readUntil.Store(nil) }

func RetryReads(end time.Time) func() {
	old := readUntil.Swap(&end)
	return func() { readUntil.Store(old) }
}

func ReadDeadline(fallback time.Time) time.Time {
	if end := readUntil.Load(); end != nil && !end.IsZero() && (fallback.IsZero() || end.Before(fallback)) {
		return *end
	}
	return fallback
}

// 只有读系统调用才在此处重试。不存在、路径类型、坏内容、忙锁各有自己的处理。
func systemProblem(err error) bool {
	var n syscall.Errno
	return errors.As(err, &n) && n != syscall.ENOENT && n != syscall.ENOTDIR && n != syscall.EISDIR && n != syscall.EWOULDBLOCK && n != syscall.ESRCH
}

func SystemRead[T any](read func() (T, error)) (T, error) {
	return readWithin(readUntil.Load(), read)
}

// 后台收检查的进程没有下一眼，但不能改变正在轮询的裁判的等待方式。
func ReadOnceOrRetry[T any](until time.Time, read func() (T, error)) (T, error) {
	if readUntil.Load() != nil {
		return read()
	}
	return readWithin(&until, read)
}
func readWithin[T any](end *time.Time, read func() (T, error)) (T, error) {
	for n := 1; ; n++ {
		v, err := read()
		if err == nil || end == nil || n >= 3 || !systemProblem(err) || !end.IsZero() && time.Until(*end) <= time.Second {
			return v, err
		}
		select {
		case <-ParentGone():
			return v, err
		case <-time.After(time.Second):
		}
		if !end.IsZero() && !time.Now().Before(*end) {
			return v, err
		}
	}
}

// ReadIssue 判断整个错误是否仅由读取失败组成。混有删除、写或收组失败时必须保留清理责任。
func ReadIssue(err error) bool {
	switch e := err.(type) {
	case *os.PathError:
		switch e.Op {
		case "open", "stat", "lstat", "read", "readdirent", "readdir", "读取", "查进程", "列进程组", "会话":
			return systemProblem(e.Err)
		}
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		for _, cause := range causes {
			if !ReadIssue(cause) {
				return false
			}
		}
		return len(causes) > 0
	case interface{ Unwrap() error }:
		return ReadIssue(e.Unwrap())
	}
	return false
}
