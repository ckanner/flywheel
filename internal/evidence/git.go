package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/sandbox"
)

var ObjectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`).MatchString

func git(ctx context.Context, dir string, env []string, flags []string, args []string, in []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	command := append(flags, "/usr/bin/git", "--no-optional-locks", "-c", "core.quotepath=false", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-c", "core.hooksPath=/dev/null", "-c", "core.pager=cat")
	code, out, err := Capture(ctx, dir, env, append(command, args...), in, OutputLimit)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		diag := string(out)
		if args[0] == "apply" && (strings.HasPrefix(diag, "error:") || strings.HasPrefix(diag, "warning:")) &&
			!strings.Contains(diag, "Operation not permitted") && !strings.Contains(diag, "Permission denied") && !strings.Contains(diag, "No space left") {
			return nil, badPatch
		}
		return nil, fmt.Errorf("git %s 失败 %s", args[0], excerpt(diag, 360))
	}
	return out, nil
}

func Diff(ctx context.Context, repo, from, to string) (converge.Changes, error) {
	var ch converge.Changes
	if !ObjectID(from) || !ObjectID(to) {
		return ch, errors.New("候选树编号无效")
	}
	base := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--ignore-submodules=none"}
	env := sandbox.Environment(os.TempDir())
	run := func(option string) ([]byte, error) {
		return git(ctx, repo, env, nil, append(base, strings.Fields(option+" "+from+" "+to+" --")...), nil)
	}
	paths, e := run("--name-only -z")
	if e != nil {
		return ch, e
	}
	delta, e := run("--unified=0")
	if e != nil {
		return ch, e
	}
	ch, e = converge.ChangesFromDiff(string(delta))
	if e != nil {
		return ch, e
	}
	// Include deletions, mode-only and binary changes and both sides of renames.
	ch.Changed = nil
	for _, raw := range bytes.Split(paths, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		if !utf8.Valid(raw) || strings.ContainsAny(string(raw), "\n\r\x00") {
			return ch, errors.New("路径包含不可显示的字符")
		}
		ch.Changed = append(ch.Changed, string(raw))
	}
	return ch, nil
}

var badPatch = errors.New("补丁不适用")

func (s Suite) patch(ctx context.Context, delta string) Prepare {
	return func(work string) error {
		cache := filepath.Dir(work) + "/cache"
		stage, e := os.MkdirTemp(filepath.Dir(work), "patch-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(stage)
		profile, e := sandbox.Profile(stage, cache, append(sandbox.Private(s.Lab.User, s.Lab.Home), s.Lab.Hidden...), true)
		if e != nil {
			return e
		}
		env := append(sandbox.Environment(cache), "GIT_CEILING_DIRECTORIES="+filepath.Dir(work))
		// Only the permitted implementation files are copied into the patch
		// directory. Git cannot modify tests, the candidate or its metadata.
		prefix := []string{"/usr/bin/sandbox-exec", "-p", profile}
		apply := func(args ...string) ([]byte, error) {
			return git(ctx, stage, env, prefix, append([]string{"apply", "--whitespace=nowarn"}, args...), []byte(delta))
		}
		stats, e := apply("--numstat", "-z", "-")
		if e != nil {
			return e
		}
		if len(stats) == 0 {
			return badPatch
		}
		identified := map[string]bool{}
		for _, item := range strings.Split(string(stats), "\x00") {
			if item == "" {
				continue
			}
			parts := strings.SplitN(item, "\t", 3)
			if len(parts) != 3 || parts[0] == "-" {
				return badPatch
			}
			name := parts[2]
			if !agreement.Local(name) || s.Project.Test(name) || !agreement.Matches(s.Page.Scope, name) {
				return badPatch
			}
			if identified[name] {
				return badPatch
			}
			b, err := Read(work, name, OutputLimit)
			if err != nil {
				return badPatch
			}
			if err = put(stage, name, b, true); err != nil {
				return err
			}
			identified[name] = true
		}
		if _, e = apply("-"); e != nil {
			return e
		}
		// Project only those files back. Any unlisted path created by
		// a malformed patch disappears with the disposable directory.
		changed := false
		for name := range identified {
			now, err := Read(stage, name, OutputLimit)
			if err != nil {
				return badPatch
			}
			before, err := Read(work, name, OutputLimit)
			if err != nil {
				return err
			}
			if bytes.Equal(before, now) {
				continue
			}
			changed = true
			if err = put(work, name, now, false); err != nil {
				return err
			}
		}
		if !changed {
			return badPatch
		}
		return nil
	}
}
