package task

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestReadFailureDoesNotEraseWork(t *testing.T) {
	read := &os.PathError{Op: "read", Path: "state.json", Err: syscall.EIO}
	write := &os.PathError{Op: "unlink", Path: "jobs/1.json", Err: syscall.EACCES}
	for _, tc := range []struct {
		e     error
		retry bool
	}{
		{nil, false}, {fmt.Errorf("状态：%w", read), true}, {errors.Join(read, read), true},
		{errors.Join(read, write), false}, {errors.Join(write, read), false}, {write, false},
		{&os.PathError{Op: "解析", Err: errors.New("null")}, false},
		{&os.PathError{Op: "stat", Err: syscall.ENOENT}, false},
		{&os.PathError{Op: "open", Err: syscall.EISDIR}, false},
		{&os.PathError{Op: "open", Err: syscall.EWOULDBLOCK}, false},
	} {
		if ReadIssue(tc.e) != tc.retry {
			t.Errorf("%v 的读错分类不对", tc.e)
		}
	}
}

func TestReadDeadlineIncludesEarlierWaits(t *testing.T) {
	restore := RetryReads(time.Now().Add(100 * time.Millisecond))
	defer restore()
	n := 0
	value, err := SystemRead(func() (int, error) { n++; return 0, syscall.ENOMEM })
	if value != 0 || !errors.Is(err, syscall.ENOMEM) || n != 1 {
		t.Fatalf("超过期限后又读了：%d %v", n, err)
	}
	if time.Until(ReadDeadline(time.Now().Add(time.Hour))) > time.Second {
		t.Error("丢了短期限")
	}
	n = 0
	value, err = ReadOnceOrRetry(time.Time{}, func() (int, error) { n++; return 1, syscall.EIO })
	if value != 1 || !errors.Is(err, syscall.EIO) || n != 1 {
		t.Errorf("不能在文件读取上再套一层重试：%d %v", n, err)
	}
}
