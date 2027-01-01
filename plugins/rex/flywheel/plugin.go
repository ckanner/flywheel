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

type Config struct{ Dir, Entry, Program, Home, Server, CLI string }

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
	entry := c.Entry
	if entry == "" {
		entry = "init.lua"
	}
	if !filepath.IsLocal(entry) || filepath.Base(entry) != entry || entry == "." || strings.EqualFold(entry, "flywheel.lua") || !utf8.ValidString(entry) || strings.IndexFunc(entry, unicode.IsControl) >= 0 {
		return plan, errors.New("Rex 配置文件名无效或与飞轮模块同名")
	}
	main, e := read(c.Dir, entry)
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
	main.After = withImport(main.Before)
	plan.dir = c.Dir
	plan.files = []file{plugin, main}
	var identity strings.Builder
	identity.WriteString(strconv.Quote(c.Dir))
	for _, f := range plan.files {
		fmt.Fprintf(&identity, "/%q/%t/%o/%s/%s", f.Name, f.Present, f.Mode, agreement.Digest(f.Before), agreement.Digest(f.After))
	}
	plan.ID = agreement.Digest(identity.String())
	return plan, nil
}

// Put the module before executable Lua, including an early return. Only
// skip blank lines and ordinary header comments. A matching string later
// on could be a comment, a multiline string or an inactive conditional.
func withImport(before string) string {
	end := 0
	for ln := range strings.Lines(before) {
		s := strings.TrimSpace(ln)
		if s == importLine {
			return before
		}
		if s != "" && (!strings.HasPrefix(s, "--") || strings.HasPrefix(s, "--[")) {
			break
		}
		end += len(ln)
	}
	head := before[:end]
	if head != "" && !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	return head + importLine + "\n" + before[end:]
}

func (p Plan) String() string {
	var s strings.Builder
	for _, f := range p.files {
		if f.Before == f.After {
			continue
		}
		fmt.Fprintf(&s, "--- %s\n", filepath.Join(p.dir, f.Name))
		add := f.After
		if f.Name != "flywheel.lua" {
			// Existing configuration can contain secrets. Show only the insertion.
			add = "-- 在已有语句之前加载\n" + importLine + "\n"
		}
		s.WriteString(add)
	}
	if s.Len() == 0 {
		return "Rex 配置已是这一版\n"
	}
	fmt.Fprintf(&s, "需要快捷键时可在 Rex 设置中绑定，默认不绑定。核对以上内容后，带原参数和 --apply %s 再运行一次。\n", p.ID)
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
