package converge

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Changes is what one round changed, computed by the engine from the
// difference between two candidates (plan.md 5.2 rule 3): never from what a
// model says it changed.
type Changes struct {
	// Changed lists changed files (code), section IDs (plan) or criterion IDs
	// (architect lane).
	Changed []string `json:"changed,omitempty"`
	// Lines holds, per file, the new-side lines added or rewritten this round.
	// A pure deletion counts the lines on both sides of the deletion point.
	Lines map[string][]LineRange `json:"lines,omitempty"`
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// hunk is a parsed hunk header with the line counts still to be read.
type hunk struct{ newStart, oldLeft, newLeft int }

func parseHunk(l string) (hunk, bool) {
	m := hunkHeader.FindStringSubmatch(l)
	if m == nil {
		return hunk{}, false
	}
	count := func(s string) int {
		if s == "" {
			return 1
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	start, _ := strconv.Atoi(m[3])
	return hunk{newStart: start, oldLeft: count(m[2]), newLeft: count(m[4])}, true
}

// consume advances the hunk by one body line and reports whether the line
// belonged to it.
func (h *hunk) consume(l string) bool {
	switch {
	case h.oldLeft <= 0 && h.newLeft <= 0:
		return strings.HasPrefix(l, `\`)
	case strings.HasPrefix(l, "+") && h.newLeft > 0:
		h.newLeft--
	case strings.HasPrefix(l, "-") && h.oldLeft > 0:
		h.oldLeft--
	case strings.HasPrefix(l, " ") && h.oldLeft > 0 && h.newLeft > 0:
		h.oldLeft--
		h.newLeft--
	case strings.HasPrefix(l, `\`):
	default:
		return false
	}
	return true
}

// ChangesFromDiff reads a unified diff of the previous candidate against the
// current one (any context size, e.g. `git diff -U0 prev cur`) and returns the
// changed files and changed new-side lines.
func ChangesFromDiff(diff string) (Changes, error) {
	ch := Changes{Lines: map[string][]LineRange{}}
	var file, oldFile string
	lines := map[string]map[int]bool{}
	mark := func(n int) {
		if n < 1 || file == "" {
			return
		}
		if lines[file] == nil {
			lines[file] = map[int]bool{}
		}
		lines[file][n] = true
	}
	addChanged := func(p string) {
		if p != "" && !contains(ch.Changed, p) {
			ch.Changed = append(ch.Changed, p)
		}
	}
	var h *hunk
	newLine := 0
	// group state: a run of consecutive -/+ lines inside a hunk.
	groupAdds, groupDels := false, false
	flushGroup := func() {
		if groupDels && !groupAdds {
			mark(newLine - 1)
			mark(newLine)
		}
		groupAdds, groupDels = false, false
	}
	for _, l := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		if h != nil && h.consume(l) {
			switch {
			case strings.HasPrefix(l, "+"):
				mark(newLine)
				newLine++
				groupAdds = true
			case strings.HasPrefix(l, "-"):
				groupDels = true
			case strings.HasPrefix(l, " "):
				flushGroup()
				newLine++
			}
			continue
		}
		flushGroup()
		h = nil
		switch {
		case strings.HasPrefix(l, "diff --git "):
			file, oldFile = "", ""
		case strings.HasPrefix(l, "--- "):
			oldFile = diffPath(l[4:])
		case strings.HasPrefix(l, "+++ "):
			file = diffPath(l[4:])
			if file == "" { // deleted file: no new-side lines
				addChanged(oldFile)
			} else {
				addChanged(file)
			}
		case strings.HasPrefix(l, "Binary files "):
			if m := binaryLine.FindStringSubmatch(l); m != nil {
				if p := diffPath(m[2]); p != "" {
					addChanged(p)
				} else {
					addChanged(diffPath(m[1]))
				}
			}
		case strings.HasPrefix(l, "@@"):
			hk, ok := parseHunk(l)
			if !ok {
				return Changes{}, fmt.Errorf("converge: malformed hunk header %q", l)
			}
			if file == "" && oldFile == "" {
				return Changes{}, fmt.Errorf("converge: hunk before file header %q", l)
			}
			newLine = hk.newStart
			if hk.newLeft == 0 { // pure deletion header: the start names the line before
				newLine++
			}
			h = &hk
		}
	}
	flushGroup()
	for f, set := range lines {
		ch.Lines[f] = toRanges(set)
	}
	sort.Strings(ch.Changed)
	return ch, nil
}

var binaryLine = regexp.MustCompile(`^Binary files (\S+) and (\S+) differ$`)

func diffPath(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	if s == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		s = s[2:]
	}
	return s
}

func toRanges(set map[int]bool) []LineRange {
	ns := make([]int, 0, len(set))
	for n := range set {
		ns = append(ns, n)
	}
	sort.Ints(ns)
	var out []LineRange
	for _, n := range ns {
		if k := len(out); k > 0 && out[k-1].End+1 == n {
			out[k-1].End = n
			continue
		}
		out = append(out, LineRange{n, n})
	}
	return out
}

// OnChangedLines reports whether any file-lines evidence overlaps a line
// changed this round. Only the cited lines count: a citation in a changed file
// whose lines were not touched does not (plan.md 5.2 rule 3).
func OnChangedLines(ev []Evidence, lines map[string][]LineRange) bool {
	for _, e := range ev {
		if e.Kind != EvidenceFileLines {
			continue
		}
		p, ok := CleanPath(e.Path)
		if !ok {
			continue
		}
		s, end := e.StartLine, endLine(e)
		for _, r := range lines[p] {
			if s <= r.End && r.Start <= end {
				return true
			}
		}
	}
	return false
}

func endLine(e Evidence) int {
	if e.EndLine == 0 {
		return e.StartLine
	}
	return e.EndLine
}

// PatchFiles lists the files a unified diff touches (both sides).
func PatchFiles(patch string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") {
			if p := diffPath(l[4:]); p != "" && !contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// SplitHunks cuts a unified diff into one self-contained patch per hunk
// ("修改块"; hunks in different files count separately), each carrying its
// file header. A patch with one hunk comes back as one element.
func SplitHunks(patch string) []string {
	var out []string
	var header []string
	var cur *strings.Builder
	var h *hunk
	flush := func() {
		if cur != nil {
			out = append(out, cur.String())
			cur = nil
		}
	}
	for _, l := range strings.Split(strings.TrimRight(strings.ReplaceAll(patch, "\r\n", "\n"), "\n"), "\n") {
		if h != nil && h.consume(l) {
			cur.WriteString(l + "\n")
			continue
		}
		h = nil
		if hk, ok := parseHunk(l); ok {
			flush()
			cur = &strings.Builder{}
			for _, x := range header {
				cur.WriteString(x + "\n")
			}
			cur.WriteString(l + "\n")
			h = &hk
			continue
		}
		flush()
		if strings.HasPrefix(l, "diff --git ") || (strings.HasPrefix(l, "--- ") && !headerOpen(header)) {
			header = nil
		}
		header = append(header, l)
	}
	flush()
	return out
}

// headerOpen reports a file header that has not reached its "+++" line yet.
func headerOpen(header []string) bool {
	for _, x := range header {
		if strings.HasPrefix(x, "+++ ") {
			return false
		}
	}
	return len(header) > 0 && strings.HasPrefix(header[0], "diff --git ")
}
