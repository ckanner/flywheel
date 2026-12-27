// Package design captures a designer's export without executing any part of it.
// Only the manifest and its named, bounded assets can enter another session.
package design

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type Page struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Empty   string `json:"empty"`
	Working string `json:"working"`
	Error   string `json:"error"`
	Done    string `json:"done"`
	Before  string `json:"before,omitempty"`
}

func (p Page) states() []string { return []string{p.Empty, p.Working, p.Error, p.Done} }

type Manifest struct {
	Source   string   `json:"source"`
	Audience string   `json:"audience"`
	Goal     string   `json:"goal"`
	Entry    string   `json:"entry,omitempty"`
	Pages    []Page   `json:"pages"`
	Assets   []string `json:"assets,omitempty"`
	Rules    string   `json:"rules,omitempty"`
	Samples  []string `json:"samples,omitempty"`
}
type Bundle struct {
	Manifest  Manifest
	Files     map[string]string
	KeepStyle bool `json:",omitempty"`
}

func hash(v any) string                  { return agreement.Digest(string(task.JSON(v))) }
func (b Bundle) ID() string              { return hash(b) }
func (b Bundle) Root(home string) string { return filepath.Join(home, "designs", b.ID(), "assets") }
func (b Bundle) Reviewer() string {
	if b.Manifest.Source == "stitch" {
		return "codex"
	}
	return "agy"
}

var pageID = regexp.MustCompile(`^P[1-9][0-9]{0,5}$`).MatchString
var digest = regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString

func text(v string) bool {
	return strings.TrimSpace(v) != "" && len(v) <= 8192 && !strings.ContainsRune(v, 0)
}
func (b Bundle) Missing() []string {
	var result []string
	for _, p := range b.Manifest.Pages {
		for i, name := range p.states() {
			if name == "" {
				result = append(result, p.ID+" "+[]string{"空", "进行中", "出错", "完成"}[i])
			}
		}
	}
	return result
}

func (b Bundle) list() (map[string]bool, error) {
	m := b.Manifest
	if !slices.Contains([]string{"claude-design", "stitch", "existing"}, m.Source) || !text(m.Audience) || !text(m.Goal) || len(m.Pages) == 0 || len(m.Pages) > 100 {
		return nil, errors.New("稿件需要来源、受众、目标和逐页清单")
	}
	files, folded, seen := map[string]bool{}, map[string]string{}, map[string]bool{}
	add := func(name string, picture bool) error {
		fold := strings.ToLower(name)
		if strings.ContainsAny(name, "\t") || !fs.ValidPath(name) || filepath.Base(name) != name || strings.HasPrefix(fold, ".") || strings.ContainsAny(name, "\r\n\\:\x00") || len(name) > 196 || fold == "design.json" ||
			(folded[fold] != "" && folded[fold] != name) {
			return fmt.Errorf("稿件文件名无效或冲突 %q", name)
		}
		ext := filepath.Ext(fold)
		img := slices.Contains([]string{".jpg", ".jpeg", ".png"}, ext)
		if !img && (picture || !slices.Contains([]string{".html", ".css", ".js", ".svg", ".woff2"}, ext)) {
			return fmt.Errorf("不支持的稿件类型 %s", name)
		}
		folded[fold], files[name] = name, img
		return nil
	}
	if m.Source != "existing" && (b.KeepStyle || !strings.HasSuffix(m.Entry, ".html")) {
		return nil, errors.New("新稿要有可以操作的 HTML 入口和四个状态")
	}
	if m.Entry != "" {
		if !strings.HasSuffix(m.Entry, ".html") {
			return nil, errors.New("入口应是 HTML 文件")
		}
		if err := add(m.Entry, false); err != nil {
			return nil, err
		}
	}
	for _, name := range m.Assets {
		if err := add(name, false); err != nil {
			return nil, err
		}
	}
	redesign := len(m.Samples) > 0 || m.Rules != ""
	for _, p := range m.Pages {
		if !pageID(p.ID) || seen[p.ID] || !text(p.Title) || p.Done == "" {
			return nil, errors.New("每页需要唯一的 P 编号、标题和完成状态截图")
		}
		seen[p.ID] = true
		if redesign && p.Before == "" {
			return nil, fmt.Errorf("整片改版缺少 %s 改前截图", p.ID)
		}
		for _, v := range append(p.states(), p.Before) {
			if v != "" {
				if e := add(v, true); e != nil {
					return nil, e
				}
			}
		}
	}
	if missing := b.Missing(); len(missing) > 0 && !b.KeepStyle {
		return nil, fmt.Errorf("缺少 %s。补齐后再导入，或由你选择沿用现有样式 --keep-style", strings.Join(missing, "、"))
	}
	if redesign {
		if !text(m.Rules) || len(m.Samples) < 2 || len(m.Samples) > 3 {
			return nil, errors.New("整片改版要先定规则和两到三张样板页")
		}
		sample := map[string]bool{}
		for _, id := range m.Samples {
			if !seen[id] || sample[id] {
				return nil, fmt.Errorf("样板页不存在或重复 %s", id)
			}
			sample[id] = true
		}
	}
	return files, nil
}

func scan(root string, b Bundle, match bool, consume func(string, []byte) error) error {
	files, e := b.list()
	if e != nil {
		return e
	}
	if len(files) > 512 || match && len(files) != len(b.Files) {
		return errors.New("稿件文件数量不符或过多")
	}
	n := 0
	for name, picture := range files {
		raw, e := evidence.Read(root, name, exercise.Limit)
		if e != nil {
			return e
		}
		n += len(raw)
		if len(raw) == 0 || n > 64<<20 || picture && !exercise.Image(raw) {
			return fmt.Errorf("文件过大、为空或图片不能打开 %s", name)
		}
		sum := agreement.Digest(string(raw))
		if match && b.Files[name] != sum {
			return fmt.Errorf("稿件已变化 %s", name)
		}
		if !match {
			b.Files[name] = sum
		}
		if consume != nil {
			if err := consume(name, raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func readJSON(dir, name string, out any) error {
	b, e := evidence.Read(dir, name, 1<<20)
	if e != nil {
		return e
	}
	if e = task.DecodeInput(b, out); e != nil {
		return e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(out)
}

func Import(home, src string, keep bool) (Bundle, error) {
	b := Bundle{KeepStyle: keep, Files: map[string]string{}}
	if err := readJSON(src, "design.json", &b.Manifest); err != nil {
		return b, err
	}
	if err := scan(src, b, false, nil); err != nil {
		return b, err
	}
	root := filepath.Join(home, "designs")
	if e := os.MkdirAll(root, 0700); e != nil {
		return b, e
	}
	temp, e := os.MkdirTemp(root, ".receiving-")
	if e != nil {
		return b, e
	}
	defer os.RemoveAll(temp)
	if e = os.Mkdir(temp+"/assets", 0700); e != nil {
		return b, e
	}
	if e = scan(src, b, true, func(n string, v []byte) error { return os.WriteFile(filepath.Join(temp, "assets", n), v, 0400) }); e != nil {
		return b, e
	}
	if e = os.WriteFile(temp+"/bundle.json", task.JSON(b), 0400); e != nil {
		return b, e
	}
	path := filepath.Join(root, b.ID())
	if _, e = os.Lstat(path); os.IsNotExist(e) {
		if e = unix.RenamexNp(temp, path, unix.RENAME_EXCL); e != nil && !os.IsExist(e) {
			return b, e
		}
	}
	return Load(home, b.ID())
}
func Load(home, id string) (Bundle, error) {
	var b Bundle
	if !digest(id) {
		return b, errors.New("请使用完整稿号")
	}
	root := filepath.Join(home, "designs", id)
	if err := readJSON(root, "bundle.json", &b); err != nil {
		return b, err
	}
	if b.ID() != id {
		return b, errors.New("稿件清单与稿号不符")
	}
	return b, scan(b.Root(home), b, true, nil)
}

// Copy verified bytes into an owned, read-only reference directory. No
// planner-supplied URL or absolute path is opened.
func (b Bundle) Copy(home, dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return errors.New("稿件目标不是独立目录")
	}
	return scan(b.Root(home), b, true, func(name string, data []byte) error {
		p := filepath.Join(dir, name)
		f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
		if os.IsExist(e) {
			old, err := evidence.Read(dir, name, exercise.Limit)
			if err == nil && bytes.Equal(old, data) {
				return nil
			}
		}
		if e != nil {
			return e
		}
		_, e = f.Write(data)
		return errors.Join(e, f.Close())
	})
}
func (b Bundle) Verify(dir string) error { return scan(dir, b, true, nil) }

// Preview reopens every file against the signed manifest. Never serve a
// directory or an arbitrary path from the designer's package.
func (b Bundle) Preview(home string, p *exercise.Preview) error {
	p.Entry = b.Manifest.Entry
	p.Assets = map[string][]byte{}
	if e := scan(b.Root(home), b, true, func(name string, raw []byte) error {
		p.Assets[name] = raw
		return nil
	}); e != nil {
		return e
	}
	for _, page := range b.Manifest.Pages {
		names := append(page.states(), page.Before)
		for i, name := range names {
			if name != "" {
				caption := page.ID + " " + page.Title + " · " + []string{"空", "进行中", "出错", "完成", "原版"}[i]
				p.Pictures = append(p.Pictures, exercise.Picture{Caption: caption, Data: p.Assets[name]})
			}
		}
	}
	return nil
}

func (b Bundle) Pictures(home string) (map[string][]byte, error) {
	out := map[string][]byte{}
	e := scan(b.Root(home), b, true, func(n string, v []byte) error {
		if exercise.Image(v) {
			out["design-"+n] = v
		}
		return nil
	})
	return out, e
}
