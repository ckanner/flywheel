package sre

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

const marker = "alerts.enabled"
const prefix = "fw-alerts-v1 "

var ErrDisabled = errors.New("飞轮排障和告警处理已关闭。需要时运行 fw alerts on，再重试")
var badSwitch = errors.New("无法核对 alerts.enabled，已阻止排障和告警处理，请检查文件和权限")

// A missing marker is off, even for homes with fully configured channels.
// Each activation has a fresh identity. A worker from a previous activation
// cannot silently resume when the user turns the switch back on.
type Permit struct{ home, id string }

func Status(home string) (Permit, error) {
	st, e := os.Lstat(filepath.Join(home, marker))
	if os.IsNotExist(e) {
		return Permit{}, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return Permit{}, badSwitch
	}
	b, e := evidence.Read(home, marker, 96)
	id := strings.TrimSuffix(strings.TrimPrefix(string(b), prefix), "\n")
	if e != nil || !task.ValidInstance(id) || string(b) != prefix+id+"\n" {
		return Permit{}, badSwitch
	}
	return Permit{home, id}, nil
}

func (p Permit) Enabled() bool { return p.id != "" }
func (p Permit) Check() error {
	if !p.Enabled() {
		return ErrDisabled
	}
	now, e := Status(p.home)
	if e != nil {
		return e
	}
	if !now.Enabled() {
		return ErrDisabled
	}
	if now != p {
		return errors.New("排障和告警开关已变更，请重新核对后再启动")
	}
	return nil
}
func Require(home string) (Permit, error) {
	p, e := Status(home)
	if e == nil && !p.Enabled() {
		e = ErrDisabled
	}
	return p, e
}

// Only publish complete, private markers. Never replace an existing file
// or modify the alert client configuration, routes or queued events.
func SetEnabled(home string, on bool) error {
	p, e := Status(home)
	if e != nil || p.Enabled() == on {
		return e
	}
	if !on {
		return os.Remove(filepath.Join(home, marker))
	}
	if e := os.MkdirAll(home, 0700); e != nil {
		return e
	}
	root, e := os.OpenRoot(home)
	if e != nil {
		return e
	}
	defer root.Close()
	id := task.Token()
	name := "." + marker + "-" + id
	f, e := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer root.Remove(name)
	_, e = f.WriteString(prefix + id + "\n")
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return root.Link(name, marker)
}
