package report

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

// A successful request can return just a header or labels. The quotation
// must cover a real observation from this window. Interpretation of that
// observation is still checked independently by the report reviewer.
func (f Evidence) includesSample(quote string) bool {
	from, a := time.Parse(time.RFC3339Nano, f.From)
	to, b := time.Parse(time.RFC3339Nano, f.To)
	if a != nil || b != nil || !to.After(from) || f.External || f.Problem != "" {
		return false
	}
	var payload struct {
		Series  []struct{ Samples []json.RawMessage }
		Streams []struct{ Entries []json.RawMessage }
	}
	if json.Unmarshal([]byte(f.Text), &payload) != nil {
		return false
	}
	quoted := func(raw json.RawMessage, t time.Time) bool {
		if t.Before(from) || t.After(to) || len(raw) < 3 || raw[0] != '{' {
			return false
		}
		return strings.Contains(quote, strings.TrimSpace(string(raw[1:len(raw)-1])))
	}
	switch f.Tool {
	case "grafana_query_metrics", "sample":
		for _, s := range payload.Series {
			for _, row := range s.Samples {
				var item struct {
					Time  *float64 `json:"tsSec"`
					Value string
				}
				if json.Unmarshal(row, &item) != nil || item.Time == nil {
					continue
				}
				number, e := strconv.ParseFloat(item.Value, 64)
				if e != nil || math.IsNaN(number) || math.IsInf(number, 0) {
					continue
				}
				sec, frac := math.Modf(*item.Time)
				if quoted(row, time.Unix(int64(sec), int64(math.Round(frac*1e9)))) {
					return true
				}
			}
		}
	case "grafana_query_logs":
		for _, s := range payload.Streams {
			for _, row := range s.Entries {
				var item struct{ ISOTime, Line string }
				if json.Unmarshal(row, &item) != nil || !text(item.Line) || strings.TrimSpace(item.Line) == "[redacted]" {
					continue
				}
				if at, e := time.Parse(time.RFC3339Nano, item.ISOTime); e == nil && quoted(row, at) {
					return true
				}
			}
		}
	}
	return false
}
