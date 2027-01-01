package evidence

import (
	"regexp"
	"slices"
	"strings"
)

var (
	// Do not rewrite ordinary numbers, assertions or symbol names.
	varyingTime = regexp.MustCompile(`\b(?:\d{4}-\d\d-\d\d[T ])?\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?\b`)
	varyingAddr = regexp.MustCompile(`\b0[xX][0-9A-Fa-f]{6,}\b`)
	duration    = regexp.MustCompile(`\b\d+(?:\.\d+)?[ \t]*(?:ns|us|µs|ms|s|sec|seconds?)\b`)
)

// Keep the raw excerpt and digest on the measurement. The feedback used for
// progress compares terminal test names or a diagnostic without clock noise.
func diagnosis(m Measurement, tests Tests) string {
	var names []string
	for id, v := range tests {
		if v.Outcome == Failed || v.Outcome == Ambiguous {
			names = append(names, id)
		}
	}
	if len(names) > 0 {
		slices.Sort(names)
		text := strings.Join(names, "、")
		if len(text) > 1200 {
			return "失败项 " + excerpt(text, 1024) + " · " + fingerprint(names)
		}
		return "失败项 " + text
	}
	text := varyingTime.ReplaceAllString(m.Detail, "<time>")
	text = varyingAddr.ReplaceAllString(text, "<address>")
	return duration.ReplaceAllString(text, "<duration>")
}
