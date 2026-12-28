package task

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// RemoveCopy stops between batches, including within a single large
// check tree. Leave the original path in place for state and a later stop.
func RemoveCopy(path string, end time.Time) error {
	rel, ok := relative(path)
	if match, _ := filepath.Match("rounds/*/*/tree", rel); !ok || !match || end.IsZero() {
		return errors.New("旧检查副本的路径或期限无效")
	}
	if err := checkChange(rel); err != nil {
		return err
	}
	parent, err := root.OpenFile(filepath.Dir(rel), copyDirectory, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	return removeDirectory(parent, "tree", func() error {
		if !time.Now().Before(end) {
			return os.ErrDeadlineExceeded
		}
		if Orphaned() || !Current() {
			return errTaskChanged
		}
		return nil
	})
}

const copyDirectory = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Work relative to open directory descriptors. Never traverse a link in a
// checkout, even when it points to another file inside the task.
func removeDirectory(parent *os.File, name string, check func() error) error {
	for {
		if err := check(); err != nil {
			return err
		}
		err := unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		if err == nil || err == unix.ENOENT {
			return nil
		}
		if err != unix.ENOTEMPTY && err != unix.EEXIST {
			return err
		}
		if err := removeBatch(parent, name, check); err != nil {
			return err
		}
	}
}

// Reopen after each batch. Removing entries can invalidate the directory
// offset. Do not retain a descriptor for every batch of the same folder.
func removeBatch(parent *os.File, name string, check func() error) error {
	fd, err := unix.Openat(int(parent.Fd()), name, copyDirectory, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	defer dir.Close()
	names, err := dir.Readdirnames(64)
	if err != nil && err != io.EOF {
		return err
	}
	for _, child := range names {
		err := unix.Unlinkat(fd, child, 0)
		if err == nil || err == unix.ENOENT {
			continue
		}
		if err == unix.EISDIR || err == unix.EPERM || err == unix.EACCES {
			if e := removeDirectory(dir, child, check); e != unix.ENOTDIR {
				err = e
			}
		}
		if err != nil {
			return &os.PathError{Op: "remove", Path: child, Err: err}
		}
	}
	return nil
}
