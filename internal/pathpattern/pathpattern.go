// Package pathpattern is the one path-pattern syntax for test files: both
// verify.protected-test-patterns and convergence.test-paths are matched by
// Match (plan.md 4: the project's test-file path rule; step1b-wiring 5).
//
// A pattern is a glob over a slash-separated path relative to the repository
// root:
//
//   - "**" matches any run of characters, "/" included; "**/" also matches
//     no directory at all, so "**/*.test.ts" matches "a.test.ts" and
//     "src/x/a.test.ts", and "tests/**" matches everything under tests/;
//   - "*" matches any run of characters other than "/", "?" one character
//     other than "/", "[...]" a character class ("[^...]" negates, as in
//     path.Match and in a regular expression), and "\" makes the next
//     character literal;
//   - a trailing "/" matches everything under that directory ("tests/" is
//     "tests/**").
//
// The whole path must match. For compatibility, a pattern that also compiles
// as a Go regular expression matches wherever that unanchored expression
// matches: protected test patterns were regular expressions, and every path an
// earlier pattern matched (as a regular expression or as the earlier
// path.Match glob with "dir/") still matches.
package pathpattern

import (
	"errors"
	"regexp"
	"strings"
)

// Pattern is one compiled pattern: the glob form, the regular-expression
// form, or both (either matching is a match).
type Pattern struct {
	glob *regexp.Regexp
	re   *regexp.Regexp
}

// Compile compiles pattern. It fails only when the pattern is neither a valid
// glob nor a valid regular expression, or is blank.
func Compile(pattern string) (Pattern, error) {
	if strings.TrimSpace(pattern) == "" {
		return Pattern{}, errors.New("blank path pattern")
	}
	glob, gerr := globRegexp(pattern)
	re, rerr := regexp.Compile(pattern)
	if gerr != nil && rerr != nil {
		return Pattern{}, errors.New("path pattern " + pattern + " is neither a glob (" + gerr.Error() + ") nor a regular expression (" + rerr.Error() + ")")
	}
	return Pattern{glob: glob, re: re}, nil
}

// Match reports whether slash path p matches the compiled pattern.
func (pt Pattern) Match(p string) bool {
	return pt.glob != nil && pt.glob.MatchString(p) || pt.re != nil && pt.re.MatchString(p)
}

// Match reports whether p matches pattern; an invalid pattern matches nothing.
func Match(pattern, p string) bool {
	pt, err := Compile(pattern)
	return err == nil && pt.Match(p)
}

// MatchAny reports whether p matches any of patterns.
func MatchAny(patterns []string, p string) bool {
	for _, pattern := range patterns {
		if Match(pattern, p) {
			return true
		}
	}
	return false
}

// Valid reports why pattern cannot be used (nil when it can).
func Valid(pattern string) error {
	_, err := Compile(pattern)
	return err
}

// globRegexp translates the glob form into an anchored regular expression.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	dir := strings.HasSuffix(glob, "/")
	runes := []rune(glob)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; r {
		case '*':
			if i+1 < len(runes) && runes[i+1] == '*' {
				i++
				if i+1 < len(runes) && runes[i+1] == '/' && (i == 1 || runes[i-2] == '/') {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '\\':
			if i+1 == len(runes) {
				return nil, errors.New("trailing escape")
			}
			i++
			b.WriteString(regexp.QuoteMeta(string(runes[i])))
		case '[':
			end := i + 1
			if end < len(runes) && runes[end] == '^' {
				end++
			}
			if end < len(runes) && runes[end] == ']' {
				end++
			}
			for end < len(runes) && runes[end] != ']' {
				end++
			}
			if end == len(runes) {
				return nil, errors.New("unclosed character class")
			}
			class := runes[i+1 : end]
			b.WriteString("[")
			if len(class) > 0 && class[0] == '^' {
				b.WriteString("^/")
				class = class[1:]
			}
			for _, c := range class {
				if c == '\\' || c == '[' || c == ']' {
					b.WriteString(`\`)
				}
				b.WriteRune(c)
			}
			b.WriteString("]")
			i = end
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	if dir {
		b.WriteString(".*")
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// Glob is the anchored, repo-relative form for new project policies. Do not
// use the legacy regular expression fallback when granting write access.
func Glob(pattern string) (*regexp.Regexp, error) {
	if strings.TrimSpace(pattern) == "" || strings.HasPrefix(pattern, "/") || strings.Contains(pattern, "\\") || strings.ContainsAny(pattern, "\r\n\x00") {
		return nil, errors.New("expected a relative glob")
	}
	for _, p := range strings.Split(strings.TrimSuffix(pattern, "/"), "/") {
		if p == ".." || p == "." || p == "" {
			return nil, errors.New("unsafe path component")
		}
	}
	return globRegexp(pattern)
}
