// Package exercise binds real interactions with a disposable application to
// an approved list of steps. The operator never decides whether a step passed.
package exercise

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
)

const Limit = 8 << 20

type Step struct {
	ID, Criterion, Expected, Do string
	Compare                     bool
}

func Steps(list []agreement.Criterion) []Step {
	var r []Step
	for _, a := range list {
		for _, x := range a.Actions() {
			r = append(r, Step{x.ID, a.ID, a.Text, x.Text, a.Compare})
		}
	}
	return r
}

// The one command is already frozen in the application configuration.
// Only data fields are available to the operator.
type Move struct {
	ID     string   `json:"id"`
	Method string   `json:"method"`
	Path   string   `json:"path"`
	Body   string   `json:"body"`
	Args   []string `json:"args"`
}
type Script struct {
	Blocked string `json:"blocked"`
	Moves   []Move `json:"moves"`
}

type Observation struct {
	ID, Action, Seen string
	Status           int
	Artifact, Digest string
}
type Mark struct {
	ID         string `json:"id"`
	Conclusion string `json:"conclusion"`
	Quote      string `json:"quote"`
	Why        string `json:"why"`
}
type Verdict struct {
	Marks []Mark `json:"marks"`
}

type Report struct {
	References                        map[string]string `json:",omitempty"`
	Directions                        []string          `json:",omitempty"`
	Format                            string            `json:",omitempty"`
	Candidate, Mode, Operator, Reader string
	Authors                           []string
	Steps                             []Step
	Observations                      []Observation
	Marks                             []Mark
}

func (r Report) Visual() bool { return r.Mode == "browser" || r.Mode == "desktop" }

func (r Report) Independent() bool {
	return len(r.Authors) > 0 && r.Operator == "codex" && (r.Reader == "agy" || r.Reader == "claude") && !slices.Contains(r.Authors, r.Reader)
}

// Some read-only clients refuse .bin even for plain text. The extension
// describes the original bytes. Never re-encode, trim or escape the proof.
func textOutput(data []byte) bool { return utf8.Valid(data) && !bytes.ContainsRune(data, 0) }

func (r Report) artifact(step Step, text bool) string {
	if r.Visual() {
		if r.Format == "jpeg" {
			return step.ID + ".jpg"
		}
		return step.ID + ".png"
	}
	if text {
		return step.ID + ".txt"
	}
	return step.ID + ".bin"
}
func validStep(id string) bool {
	if len(id) < 2 || id[0] != 'A' || len(id) > 64 {
		return false
	}
	for _, c := range id[1:] {
		if c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
func (r Report) Evidence(dir string) (map[string][]byte, error) {
	if !r.Independent() || !evidence.ObjectID(r.Candidate) || len(r.Steps) == 0 || len(r.Observations) != len(r.Steps) || !slices.Contains([]string{"browser", "desktop", "http", "cli"}, r.Mode) {
		return nil, errors.New("操作记录不完整或判读方不独立")
	}
	files := map[string][]byte{}
	total := 0
	for i, step := range r.Steps {
		obs := r.Observations[i]
		if !validStep(step.ID) || step.ID != obs.ID || obs.Artifact != r.artifact(step, true) && obs.Artifact != r.artifact(step, false) || files[obs.Artifact] != nil || strings.TrimSpace(obs.Action) == "" || strings.TrimSpace(obs.Seen) == "" || len(obs.Action) > 65536 || len(obs.Seen) > 65536 {
			return nil, fmt.Errorf("%s 缺少本次操作或所见", step.ID)
		}
		data, err := evidence.Read(dir, obs.Artifact, Limit)
		if err != nil || agreement.Digest(string(data)) != obs.Digest {
			return nil, fmt.Errorf("%s 的凭据缺失或发生变化", step.ID)
		}
		// Older receipts used .bin for all CLI and HTTP outputs.
		if !r.Visual() && obs.Artifact == r.artifact(step, true) && !textOutput(data) {
			return nil, fmt.Errorf("%s 的凭据不是纯文本", step.ID)
		}
		total += len(data)
		if total > 64<<20 {
			return nil, errors.New("验收证据超过 64 MiB")
		}
		if r.Visual() {
			if !Image(data) || r.Format == "jpeg" && !bytes.HasPrefix(data, []byte{0xff, 0xd8}) || r.Format != "jpeg" && !bytes.HasPrefix(data, []byte("\x89PNG")) {
				return nil, fmt.Errorf("%s 缺少有效截图", step.ID)
			}
		} else if step.Compare {
			return nil, fmt.Errorf("%s 缺少对照截图", step.ID)
		}
		files[obs.Artifact] = data
	}
	return files, nil
}
func Image(data []byte) bool {
	config, kind, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || kind != "png" && kind != "jpeg" || config.Width < 24 || config.Height < 24 || config.Width > 10000 || config.Height > 10000 || config.Width*config.Height > 24_000_000 {
		return false
	}
	_, _, e = image.Decode(bytes.NewReader(data))
	return e == nil
}
func (r Report) Validate(dir string) error {
	files, e := r.Evidence(dir)
	if e != nil {
		return e
	}
	if len(r.Marks) != len(r.Steps) {
		return errors.New("判读未覆盖每一步")
	}
	for i, m := range r.Marks {
		o := r.Observations[i]
		quote := strings.TrimSpace(m.Quote)
		if m.ID != o.ID || len(m.Why) > 8192 || strings.TrimSpace(m.Why) == "" || quote == "" || len(quote) > 8192 || m.Conclusion != "通过" && m.Conclusion != "未过" {
			return fmt.Errorf("%s 缺少独立判断、引文或理由", o.ID)
		}
		if r.Visual() {
			if ref := r.References[m.ID]; ref != "" && !strings.Contains(m.Why, ref) {
				return fmt.Errorf("%s 需在理由中逐字指出并排对照的稿件 %s", m.ID, ref)
			}
			if quote != o.Artifact {
				return fmt.Errorf("%s 判读没有指出实际截图", o.ID)
			}
		} else if !strings.Contains(o.Seen, quote) && !bytes.Contains(files[o.Artifact], []byte(quote)) {
			return fmt.Errorf("%s 的判读引文未出现在收取的证据里", o.ID)
		}
	}
	return nil
}
func (r Report) Failed() []evidence.Failure {
	var fails []evidence.Failure
	for i, m := range r.Marks {
		if m.Conclusion == "未过" && i < len(r.Observations) {
			o := r.Observations[i]
			fails = append(fails, evidence.Failure{ID: "operation-" + m.ID, Text: fmt.Sprintf("操作 %s 未通过。%s。所见 %s，证据 %s。%s", m.ID, o.Action, o.Seen, m.Quote, m.Why)})
		}
	}
	return fails
}
func (r *Report) collect(dir, action, seen string, code int, data []byte) error {
	i := len(r.Observations)
	if i >= len(r.Steps) || len(data) > Limit || !validStep(r.Steps[i].ID) {
		return errors.New("无对应操作或凭据过大")
	}
	step := r.Steps[i]
	if seen == "" && !r.Visual() {
		seen = fmt.Sprintf("退出码 %d", code)
		if r.Mode == "http" {
			seen = fmt.Sprintf("HTTP %d", code)
		}
		if textOutput(data) {
			view := data[:min(8192, len(data))]
			seen += "\n" + strings.ToValidUTF8(string(view), "�")
		}
	}
	o := Observation{ID: step.ID, Action: action, Seen: seen, Status: code, Artifact: r.artifact(step, textOutput(data)), Digest: agreement.Digest(string(data))}
	f, e := os.OpenFile(filepath.Join(dir, o.Artifact), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(data)
	if e = errors.Join(e, f.Close()); e != nil {
		return e
	}
	r.Observations = append(r.Observations, o)
	return nil
}
