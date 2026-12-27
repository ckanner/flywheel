package channel

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// An issue-only connection never loads an alert client or an alert credential.
// In a combined configuration both event types arrive on the same socket.
type IssueStream struct {
	Home, URL string
	Combined  *sre.Config
}

func (s IssueStream) key() (string, error) {
	const name = "issue-read-token"
	st, e := os.Lstat(filepath.Join(s.Home, name))
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return "", errors.New("中枢只读凭据需要本人专用的普通文件 issue-read-token")
	}
	data, e := evidence.Read(s.Home, name, 4096)
	token := strings.TrimSuffix(string(data), "\n")
	if e != nil || len(token) < 32 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("请检查 issue-read-token 的格式")
	}
	return token, nil
}

func (s IssueStream) endpoint() (*url.URL, error) {
	u, e := url.Parse(s.URL)
	if e != nil || u.User != nil || u.Hostname() == "" || u.EscapedPath() != "/v1/github/events" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("请指定 HTTPS 的 issue_stream 地址，路径为 /v1/github/events")
	}
	return u, nil
}
func (s IssueStream) Check() error {
	if s.Combined == nil {
		if _, e := s.endpoint(); e != nil {
			return e
		}
	} else if s.URL != "" {
		return errors.New("同时收告警和 issue 时只使用同一条中枢连接")
	}
	_, e := s.key()
	return e
}

type issueNotice struct {
	Type     string `json:"type"`
	BootID   string `json:"bootId"`
	Seq      int64  `json:"seq"`
	Latest   int64  `json:"latestSeq"`
	Delivery string `json:"deliveryId"`
	URL      string `json:"url"`
}

var issueDelivery = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (e issueNotice) frame() (Frame, error) {
	if !incomingString(e.BootID) {
		return Frame{}, errors.New("中枢没有给出启动编号")
	}
	if e.Type == "hello" && e.Seq == 0 && e.Latest >= 0 && e.URL == "" && e.Delivery == "" {
		return Frame{Type: e.Type, Boot: e.BootID, Latest: e.Latest}, nil
	}
	r, err := issue.Parse(e.URL)
	if e.Type != Issue || err != nil || r.URL() != e.URL || !issueDelivery.MatchString(e.Delivery) || e.Seq <= 0 {
		return Frame{}, errors.New("中枢没有给出完整的 issue 编号和链接")
	}
	return Frame{Type: e.Type, Boot: e.BootID, ID: e.URL, Identity: e.Delivery, Seq: e.Seq, Payload: task.JSON(map[string]string{"url": e.URL})}, nil
}

func (s IssueStream) Stream(ctx context.Context, boot string, seq int64, receive func([]byte) error) error {
	key, e := s.key()
	if e != nil {
		return e
	}
	if s.Combined != nil {
		if s.URL != "" {
			return errors.New("issue 的接收入口不唯一")
		}
		return s.Combined.StreamWithIssues(ctx, boot, seq, key, receive)
	}
	u, e := s.endpoint()
	if e != nil {
		return e
	}
	u.RawQuery = url.Values{"boot_id": {boot}, "after_seq": {strconv.FormatInt(seq, 10)}}.Encode()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	idle := time.AfterFunc(30*time.Second, cancel)
	defer idle.Stop()
	resp, e := client.Do(req)
	if e != nil {
		return errors.New("无法连接 issue 中枢")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		return errors.New("中枢未接受 issue 连接，请检查配置与权限")
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, 16<<10)
	for scanner.Scan() {
		idle.Reset(90 * time.Second)
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var wire issueNotice
		if task.DecodeInput(scanner.Bytes(), &wire) != nil {
			return errors.New("中枢 issue 事件不完整")
		}
		f, e := wire.frame()
		if e != nil {
			return e
		}
		if f.Type == "hello" && f.Boot == boot && f.Latest < seq {
			return errors.New("中枢序号回退，请查启动编号")
		}
		if e = receive(task.JSON(f)); e != nil {
			return e
		}
	}
	if scanner.Err() != nil {
		return errors.New("中枢 issue 流中断")
	}
	return io.EOF
}
