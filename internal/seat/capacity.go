package seat

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// Availability is the only part of a client query that crosses the job
// boundary. An absent field is not evidence of login or available quota.
type Availability struct {
	// Only a positive account/read response can establish a missing login.
	// Probe failures, missing fields and providers without auth stay unknown.
	signedOut bool
	LoggedIn  bool
	Capacity  task.Capacity
}

// A provider supplies an absolute reset time. Reaching that date only
// authorizes a fresh read. It is never proof that a task can resume.
func CheckDate(reset int64) bool {
	return reset <= 0 || !time.Now().Before(time.Unix(reset, 0))
}

func (r Request) Availability(ctx context.Context, what string) Availability {
	c := r.base()
	switch r.Client.Door {
	case "codex":
		c.Env = append(c.Env, "CODEX_HOME="+CodexHome(r.Home))
		c.Args = append(c.Args, "--no-daemon", "app-server", "--listen", "stdio://")
	case "claude":
		if what != task.Auth {
			return Availability{}
		}
		c.Args = append(c.Args, "auth", "status", "--json")
	case "agy":
		c.Args = append(c.Args, "usage", "--json")
	default:
		return Availability{}
	}
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = r.Tree, c.Env, 2*time.Second
	if r.Client.Door == "codex" {
		return account(cmd, what)
	}
	var out limited
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.lost {
		return Availability{}
	}
	if r.Client.Door == "agy" {
		cap := GeminiCapacity(out.buf.Bytes())
		return Availability{LoggedIn: cap.Known(), Capacity: cap}
	}
	var v struct{ LoggedIn bool }
	if json.Unmarshal(out.buf.Bytes(), &v) != nil {
		return Availability{}
	}
	return Availability{LoggedIn: v.LoggedIn}
}

func account(cmd *exec.Cmd, what string) Availability {
	var v Availability
	in, e := cmd.StdinPipe()
	if e != nil {
		return v
	}
	defer in.Close()
	out, e := cmd.StdoutPipe()
	if e != nil {
		return v
	}
	if e = cmd.Start(); e != nil {
		return v
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	w := json.NewEncoder(in)
	if w.Encode(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "flywheel", "version": "1"}}}) != nil {
		return v
	}
	scan := bufio.NewScanner(out)
	scan.Buffer(nil, 2<<20)
	ready := false
	for scan.Scan() {
		var res struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				Account      json.RawMessage
				RequiresAuth bool    `json:"requiresOpenaiAuth"`
				Rates        windows `json:"rateLimits"`
			}
		}
		if json.Unmarshal(scan.Bytes(), &res) != nil || res.ID == 0 {
			continue
		}
		if len(res.Error) > 0 && string(res.Error) != "null" {
			return v
		}
		switch {
		case res.ID == 1 && !ready:
			ready = true
			method := "account/rateLimits/read"
			if what == task.Auth {
				method = "account/read"
			}
			if w.Encode(map[string]any{"method": "initialized"}) != nil || w.Encode(map[string]any{"id": 2, "method": method, "params": struct{}{}}) != nil {
				return v
			}
		case res.ID == 2 && ready:
			v.signedOut = what == task.Auth && res.Result.RequiresAuth && string(res.Result.Account) == "null"
			var a struct{ Type string }
			if json.Unmarshal(res.Result.Account, &a) == nil {
				v.LoggedIn = a.Type != ""
			}
			v.Capacity = res.Result.Rates.codex()
			return v
		}
	}
	return v
}
