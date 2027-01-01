package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
)

type Setup struct {
	Root     string   `json:"root"`
	Path     string   `json:"path"`
	Content  string   `json:"content"`
	Preview  string   `json:"preview,omitempty"`
	Commands []string `json:"commands"`
	Tests    []string `json:"tests"`
}

func configPaths(home string, g project.Git) []string {
	return []string{filepath.Join(g.Dir, "project.toml"), filepath.Join(home, "projects", agreement.Digest(g.Dir), "project.toml")}
}

func ProjectPath(ctx context.Context, home, root string) (string, error) {
	g, err := project.Repository(ctx, root)
	if err != nil {
		return "", err
	}
	names := configPaths(home, g)
	folder, e := g.FolderSource(home)
	if e != nil {
		return "", e
	}
	if folder != "" {
		names[0] = filepath.Join(folder, "project.toml")
	}
	for _, name := range names {
		if st, e := os.Lstat(name); e == nil {
			if !st.Mode().IsRegular() {
				return "", errors.New("项目配置不是普通文件")
			}
			return name, nil
		} else if !os.IsNotExist(e) {
			return "", e
		}
	}
	return "", os.ErrNotExist
}

// Only inspect tracked names and the test-script declaration. The preview
// never installs packages, invokes project commands or infers pass criteria.
func Configure(ctx context.Context, home, root, apply string) (Setup, error) {
	var v Setup
	g, e := project.Repository(ctx, root)
	if e != nil {
		return v, e
	}
	v.Root = g.Dir
	src, e := g.FolderSource(home)
	if e != nil {
		return v, e
	}
	if src != "" {
		v.Root = src
	}
	if name, err := ProjectPath(ctx, home, root); err == nil {
		raw, e := evidence.Read(filepath.Dir(name), filepath.Base(name), 1<<20)
		if e != nil {
			return v, e
		}
		if _, e = agreement.ProjectFile(raw); e != nil {
			return v, e
		}
		if apply != "" {
			return v, errors.New("已有配置，未覆盖")
		}
		v.Path, v.Content = name, string(raw)
		return v, nil
	} else if !os.IsNotExist(err) {
		return v, err
	}
	v.Path = configPaths(home, g)[1]
	branch, e := g.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if e != nil {
		return v, errors.New("项目初始化需要检出一个本地分支")
	}
	head, e := g.Resolve(ctx, branch)
	if e != nil {
		return v, e
	}
	files, e := g.Run(ctx, "ls-tree", "-r", "-z", "--name-only", head)
	if e != nil {
		return v, e
	}
	tracked := strings.Split(files, "\x00")
	has := func(s string) bool { return slices.Contains(tracked, s) }
	var checks strings.Builder
	add := func(name, run string, tests ...string) {
		fmt.Fprintf(&checks, "\n[check.%s]\nrun = %q\n", name, run)
		v.Commands = append(v.Commands, run)
		v.Tests = append(v.Tests, tests...)
	}
	if has("go.mod") {
		add("go", "go test -count=1 -json ./...", "**/*_test.go")
	}
	if has("package.json") {
		manifest, e := g.Run(ctx, "show", head+":package.json")
		var pkg struct{ Scripts map[string]string }
		if e == nil && json.Unmarshal([]byte(manifest), &pkg) == nil {
			if test := strings.TrimSpace(pkg.Scripts["test"]); test != "" && !strings.Contains(test, "no test specified") {
				add("test", "npm test", "**/*.test.*", "**/*.spec.*", "**/__tests__/**")
			}
			if strings.TrimSpace(pkg.Scripts["typecheck"]) != "" {
				add("types", "npm run typecheck")
			}
		}
	}
	py := slices.ContainsFunc(tracked, func(s string) bool {
		return strings.HasSuffix(s, ".py") && (strings.HasPrefix(filepath.Base(s), "test") || strings.HasSuffix(s, "_test.py"))
	})
	if py || has("pyproject.toml") || has("pytest.ini") {
		cmd := "python3 -B -m unittest discover -v"
		if has("pytest.ini") || has("pyproject.toml") || slices.ContainsFunc(tracked, func(s string) bool { return strings.HasSuffix(s, "_test.py") }) {
			cmd = "python3 -B -m pytest -v"
		}
		add("python", cmd, "**/test*.py", "**/*_test.py")
	}
	if has("Cargo.toml") {
		add("rust", "cargo test", "**/tests/**/*.rs")
	}
	if has("Makefile") && len(v.Commands) == 0 {
		if s, e := g.Run(ctx, "show", head+":Makefile"); e == nil && strings.Contains("\n"+s, "\ntest:") {
			add("test", "make test", "**/tests/**")
		}
	}
	if len(v.Tests) == 0 {
		v.Tests = []string{}
	}
	arr, _ := json.Marshal(v.Tests)
	v.Content = fmt.Sprintf("[git]\nfrom = %q\ninto = %q\n%s\n[paths]\ntests = %s\nrisky = [\"project.toml\", \".github/**\", \"**/migrations/**\", \"**/auth/**\"]\n", branch, branch, checks.String(), arr)
	if _, e = agreement.ProjectFile([]byte(v.Content)); e != nil {
		return v, e
	}
	v.Preview = digest([]string{head, v.Root, v.Path, v.Content})
	if apply == "" {
		return v, nil
	}
	if len(v.Commands) == 0 {
		return v, fmt.Errorf("不能从项目推断检查命令，需手动提供项目配置 %s", v.Path)
	}
	if src != "" {
		if _, e := g.BindFolder(ctx, home, head); e != nil {
			return v, e
		}
	}
	if apply != v.Preview {
		return v, errors.New("分支、项目或建议已变化，未写入")
	}
	dir := filepath.Dir(v.Path)
	if e = os.MkdirAll(home, 0700); e != nil {
		return v, e
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if e = os.Mkdir(d, 0700); e != nil && !os.IsExist(e) {
			return v, e
		}
		if st, e := os.Lstat(d); e != nil || !st.IsDir() {
			return v, errors.New("配置目录经过链接，未写入")
		}
	}
	if e = writeOnce(dir, filepath.Base(v.Path), []byte(v.Content)); e != nil {
		return v, e
	}
	v.Preview = ""
	return v, nil
}

func DefaultConfig(ctx context.Context, home, root string) (string, error) {
	path, e := ProjectPath(ctx, home, root)
	if !os.IsNotExist(e) {
		return path, e
	}
	v, e := Configure(ctx, home, root, "")
	if e != nil {
		return "", e
	}
	flag := "--repo"
	if v.Root != root {
		if g, e := project.Repository(ctx, root); e == nil && v.Root != g.Dir {
			flag = "--folder"
		}
	}
	return "", fmt.Errorf("首次使用，尚未写入 %s。先核对建议，再执行 fw project %s %s --apply %s 或使用 --project 指定配置\n%s", v.Path, flag, task.ShellArg(v.Root), v.Preview, v.Content)
}
