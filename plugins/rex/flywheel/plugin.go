// Package rexplugin renders the local-only adapter for the Rex palette.
package rexplugin

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"golang.org/x/sys/unix"
)

//go:embed init.lua
var module string

type Config struct{ Dir, Program, Home, Server, CLI string }

const (
	importLine = `require("flywheel")`
	marker     = "-- fw installed file "
)

func (c Config) Source() (string, error) {
	for _, s := range []string{c.Program, c.Home, c.Server, c.CLI} {
		if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return "", errors.New("Rex 路径含无效字符")
		}
	}
	if !filepath.IsAbs(c.Program) || !filepath.IsAbs(c.Home) || c.CLI != "" && !filepath.IsAbs(c.CLI) || !filepath.IsAbs(c.Server) {
		return "", errors.New("需要本地 Rex 套接字和绝对程序路径")
	}
	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	src := strings.NewReplacer("@program@", quote(c.Program), "@home@", quote(c.Home), "@server@", quote(c.Server), "@cli@", quote(c.CLI)).Replace(module)
	return marker + agreement.Digest(src) + "\n" + src, nil
}

type file struct {
	Name          string
	Before, After string
	Present       bool
	Mode          fs.FileMode
}
type Plan struct {
	dir   string
	files []file
	ID    string
}

func read(dir, name string) (file, error) {
	f := file{Name: name, Mode: 0600}
	st, e := os.Lstat(filepath.Join(dir, name))
	if os.IsNotExist(e) {
		return f, nil
	}
	if e != nil {
		return f, e
	}
	raw, e := evidence.Read(dir, name, 2<<20)
	if e != nil {
		return f, e
	}
	f.Present = true
	f.Before, f.After, f.Mode = string(raw), string(raw), st.Mode().Perm()
	return f, nil
}
func (c Config) Preview() (Plan, error) {
	var plan Plan
	if !filepath.IsAbs(c.Dir) {
		return plan, errors.New("配置目录需要绝对路径")
	}
	src, err := c.Source()
	if err != nil {
		return plan, err
	}
	main, e := read(c.Dir, "init.lua")
	if e != nil {
		return plan, e
	}
	plugin, e := read(c.Dir, "flywheel.lua")
	if e != nil {
		return plan, e
	}
	if plugin.Present {
		hash, body, ok := strings.Cut(plugin.Before, "\n")
		if !ok || hash != marker+agreement.Digest(body) {
			return plan, errors.New("已有 flywheel.lua 并非原安装内容，已保留")
		}
	}
	plugin.After = src
	imported := false
	for ln := range strings.Lines(main.Before) {
		if strings.TrimSpace(ln) == importLine {
			imported = true
			break
		}
	}
	if !imported {
		if main.After != "" && !strings.HasSuffix(main.After, "\n") {
			main.After += "\n"
		}
		main.After += importLine + "\n"
	}
	plan.dir = c.Dir
	plan.files = []file{plugin, main}
	var identity strings.Builder
	identity.WriteString(strconv.Quote(c.Dir))
	for _, f := range plan.files {
		fmt.Fprintf(&identity, "/%t/%o/%s/%s", f.Present, f.Mode, agreement.Digest(f.Before), agreement.Digest(f.After))
	}
	plan.ID = agreement.Digest(identity.String())
	return plan, nil
}
func (p Plan) String() string {
	var s strings.Builder
	for _, f := range p.files {
		if f.Before == f.After {
			continue
		}
		fmt.Fprintf(&s, "--- %s\n", filepath.Join(p.dir, f.Name))
		add := f.After
		if f.Name == "init.lua" {
			add = strings.TrimPrefix(add, f.Before)
		}
		s.WriteString(add)
	}
	if s.Len() == 0 {
		return "Rex 配置已是这一版\n"
	}
	fmt.Fprintf(&s, "未绑定快捷键。核对以上内容后，带原参数和 --apply %s 再运行一次。\n", p.ID)
	return s.String()
}

func (p Plan) Apply(id string) error {
	if id == "" || id != p.ID {
		return errors.New("预览已变化，未写入")
	}
	if e := os.MkdirAll(p.dir, 0700); e != nil {
		return e
	}
	lock, e := os.OpenFile(p.dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_EXLOCK|unix.O_NONBLOCK, 0)
	if e != nil {
		return e
	}
	defer lock.Close()
	for _, f := range p.files {
		if e := p.matches(f); e != nil {
			return e
		}
	}
	for _, f := range p.files {
		if f.Before == f.After {
			continue
		}
		tmp, err := os.CreateTemp(p.dir, ".fw-install-")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.WriteString(f.After)
		if err = errors.Join(err, tmp.Chmod(f.Mode), tmp.Sync(), tmp.Close()); err != nil {
			return err
		}
		if err = p.matches(f); err != nil {
			return err
		}
		dst := filepath.Join(p.dir, f.Name)
		if f.Present {
			err = os.Rename(tmp.Name(), dst)
		} else {
			err = unix.RenamexNp(tmp.Name(), dst, unix.RENAME_EXCL)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func (p Plan) matches(f file) error {
	now, e := read(p.dir, f.Name)
	if e != nil {
		return e
	}
	if f.Present != now.Present || f.Mode != now.Mode || !bytes.Equal([]byte(f.Before), []byte(now.Before)) {
		return fmt.Errorf("%s 在预览之后已变化", f.Name)
	}
	return nil
}
