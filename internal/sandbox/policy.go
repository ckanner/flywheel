// Package sandbox owns disposable copies and the paths protected in all roles.
package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// OnCallDirEnv points to the same private state for the claim guard and client sandboxes.
const OnCallDirEnv = "MECLAW_ONCALL_STATE_DIR"

var Settings = []string{".git", ".mcp.json", ".agents", ".gemini", ".claude", ".codex"}

// Private must also cover the login files of clients other than the current one.
func Private(home, fwHome string) []string {
	var paths []string
	for _, rel := range []string{".aws", ".ssh", ".gnupg", ".config/gh", ".config/gcloud", ".config/rex", ".local/state/meclaw-oncall", ".lark-cli", ".config/lark-cli", ".config/lark", ".kube", ".docker", ".git-credentials", ".npmrc", ".netrc", ".claude", ".claude.json", ".codex", ".gemini", ".flywheel", "Library/Keychains", "Library/Application Support/com.superlogical.rex"} {
		paths = append(paths, filepath.Join(home, rel))
	}
	if p := os.Getenv(OnCallDirEnv); filepath.IsAbs(p) {
		paths = append(paths, filepath.Clean(p))
	}
	if fwHome != "" {
		paths = append(paths, fwHome)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func Protected(path string) bool {
	name, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(path)), "/")
	return slices.Contains(Settings, strings.ToLower(name))
}

// Profile gives an untrusted check a fresh working copy and a private cache.
// Never substitute a shell-level directory change if Seatbelt fails.
func Profile(work, cache string, hidden []string, writable bool) (string, error) {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-write*)\n")
	b.WriteString(`(allow file-write-data (literal "/dev/null") (literal "/dev/tty"))
(deny network* (local unix-socket) (remote unix-socket))
(deny process-info* (target others))
(deny signal (target others))
`)
	// A disposable copy can live inside the protected task directory. Deny
	// ancestors first, then reopen only this copy and its cache. Denies
	// inside either directory (especially .git) must still win.
	var later []string
	for _, dir := range append(slices.Clone(hidden), filepath.Join(work, ".git")) {
		if dir == "" || !filepath.IsAbs(dir) {
			return "", fmt.Errorf("保护路径无效 %q", dir)
		}
		if real, e := filepath.EvalSymlinks(dir); e == nil {
			dir = real
		}
		rule := fmt.Sprintf("(deny file-read* file-write* (subpath %s))\n", strconv.Quote(dir))
		ancestor := false
		for _, p := range []string{work, cache} {
			real, err := filepath.EvalSymlinks(p)
			if err != nil || !filepath.IsAbs(real) || real == "/" || dir == real {
				return "", fmt.Errorf("隔离目录与保护路径重合 %s", p)
			}
			if strings.HasPrefix(real, filepath.Clean(dir)+"/") {
				ancestor = true
			}
		}
		if ancestor {
			b.WriteString(rule)
		} else {
			later = append(later, rule)
		}
	}
	for _, p := range []string{work, cache} {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "", err
		}
		// getcwd and git's repository discovery stat parents. Grant only
		// metadata for those exact directories, never their contents.
		for d := filepath.Dir(real); d != "/"; d = filepath.Dir(d) {
			fmt.Fprintf(&b, "(allow file-read-metadata (literal %s))\n", strconv.Quote(d))
		}
		op := "file-read*"
		if p == cache || writable {
			op += " file-write*"
		}
		fmt.Fprintf(&b, "(allow %s (subpath %s))\n", op, strconv.Quote(real))
	}
	for _, rule := range later {
		b.WriteString(rule)
	}
	return b.String(), nil
}
func Command(work, cache string, hidden []string, writable bool, argv []string) ([]string, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, fmt.Errorf("检查命令为空")
	}
	profile, e := Profile(work, cache, hidden, writable)
	if e != nil {
		return nil, e
	}
	return append([]string{"/usr/bin/sandbox-exec", "-p", profile}, argv...), nil
}
func Environment(cache string) []string {
	var env []string
	for _, key := range []string{"PATH", "LANG", "LC_ALL", "USER", "SHELL"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return append(env, "HOME="+cache, "TMPDIR="+cache, "XDG_CACHE_HOME="+cache, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "CI=true")
}
