package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// InspectRef accepts exactly a local branch, HEAD or a full commit identity.
// Neither revisions from a model nor expressions like ref:path are accepted.
func (g Git) InspectRef(ctx context.Context, ref string) (string, error) {
	if ref == "" || ref == "HEAD" {
		return g.object(ctx, "HEAD^{commit}")
	}
	if evidence.ObjectID(ref) {
		h, e := g.object(ctx, ref+"^{commit}")
		if e != nil || h != ref {
			return "", errors.New("指定的不是提交")
		}
		return h, nil
	}
	return g.Resolve(ctx, ref)
}

type blob struct {
	id, path string
	size     int
}
type Material struct {
	Files   map[string][]byte
	Skipped []string
}

func (c Material) ReadFile(path string) ([]byte, error) {
	b, ok := c.Files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}
func (c Material) Exists(path string) bool { _, ok := c.Files[path]; return ok }
func (c Material) Write(dir string) error {
	for name, b := range c.Files {
		if !reviewable(name) {
			return errors.New("副本路径不安全")
		}
		p := filepath.Join(dir, name)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return e
		}
		f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
		if e != nil {
			return e
		}
		_, e = f.Write(b)
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
	}
	return nil
}
func reviewable(name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.Contains(name, "\\") {
		return false
	}
	for _, v := range strings.Split(name, "/") {
		s := strings.ToLower(v)
		if sandbox.Protected(s) || s == ".fw" || s == ".env" || strings.HasPrefix(s, ".env.") || s == ".ssh" || strings.HasSuffix(s, ".pem") || strings.HasSuffix(s, ".key") {
			return false
		}
	}
	return true
}

// Read blobs directly. No checkout, hooks, smudge filters, submodules,
// untracked files, symlinks, or editable project settings enter the review.
func (g Git) Material(ctx context.Context, commit, scope string) (Material, error) {
	c := Material{Files: map[string][]byte{}}
	if !evidence.ObjectID(commit) || scope != "" && !reviewable(scope) {
		return c, errors.New("审查范围无效")
	}
	raw, e := g.call(ctx, nil, nil, "ls-tree", "--full-tree", "-rlz", commit)
	if e != nil {
		return c, e
	}
	var batch []blob
	bytesIn, total := 0, 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var input strings.Builder
		for _, x := range batch {
			input.WriteString(x.id + "\n")
		}
		r, err := g.call(ctx, []byte(input.String()), nil, "cat-file", "--batch")
		if err != nil {
			return err
		}
		for _, x := range batch {
			h, rest, ok := strings.Cut(r, "\n")
			if !ok || h != fmt.Sprintf("%s blob %d", x.id, x.size) || len(rest) <= x.size || rest[x.size] != '\n' {
				return errors.New("文件正文与 Git 清单不一致")
			}
			b := []byte(rest[:x.size])
			r = rest[x.size+1:]
			if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
				c.Skipped = append(c.Skipped, x.path)
				continue
			}
			c.Files[x.path] = b
		}
		if r != "" {
			return errors.New("Git 返回了额外内容")
		}
		batch = nil
		bytesIn = 0
		return nil
	}
	for line := range strings.SplitSeq(raw, "\x00") {
		if line == "" {
			continue
		}
		meta, path, ok := strings.Cut(line, "\t")
		v := strings.Fields(meta)
		if !ok || len(v) != 4 || !evidence.ObjectID(v[2]) {
			return c, errors.New("Git 文件清单不完整")
		}
		if scope != "" && path != scope && !strings.HasPrefix(path, scope+"/") {
			continue
		}
		n, err := strconv.Atoi(v[3])
		if !slices.Contains([]string{"100755", "100644"}, v[0]) || v[1] != "blob" || !reviewable(path) || err != nil || n < 0 || n > 4<<20 {
			c.Skipped = append(c.Skipped, path)
			continue
		}
		if bytesIn+n+128 > 6<<20 {
			if e = flush(); e != nil {
				return c, e
			}
		}
		total += n
		if total > 128<<20 || len(batch)+len(c.Files) > 50000 {
			return c, errors.New("审查材料太大，请用 --path 缩小范围")
		}
		bytesIn += n + 128
		batch = append(batch, blob{v[2], path, n})
	}
	if e = flush(); e != nil {
		return c, e
	}
	if len(c.Files) == 0 {
		return c, errors.New("指定范围里没有可审查的已提交文本")
	}
	return c, nil
}
