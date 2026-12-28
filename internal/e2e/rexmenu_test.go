package e2e

import (
	"encoding/json"
	"os"
	"regexp"
)

// Exercise the installed script inside a private Rex. Only registration and
// the user's choices are scripted. Rex runs fw, decodes the live menu, and
// sends the versioned command back to this task's actual judge.
func (l *lab) exerciseMenu(invoke func(bool, ...string) []byte, delivery int) {
	l.Helper()
	dir := l.dir + "/picker config"
	args := []string{"rex", "install", "--dir", dir}
	match := regexp.MustCompile(`--apply ([0-9a-f]{64})`).FindSubmatch(invoke(true, args...))
	if match == nil {
		l.Fatal("missing install preview")
	}
	invoke(true, append(args, "--apply", string(match[1]))...)
	source, e := os.ReadFile(dir + "/flywheel.lua")
	l.ok(e)
	driver := l.dir + "/picker.lua"
	l.write(driver, `
local live, test = rex, rex.args
local actions, picks = {}, 0
local function choose(q)
  picks = picks+1
  if picks==1 then
    assert(#q.items==1 and q.items[1].id==test.id,q.title)
    return test.id
  elseif picks==2 then
    local label=test.choice=="pause" and "暂停" or "继续"
    for _,item in ipairs(q.items) do
      if item.title==label then return item.id end
    end
    error("missing "..label)
  end
  assert(picks==3 and test.choice~="pause",q.title)
  assert(q.items[1].id=="cancel" and q.items[2].id=="yes",q.title)
  return test.choice=="resume" and "yes" or "cancel"
end
local rex = {
  exec=live.exec, json=live.json, match=live.match, ui={pick=choose},
  set=function() end, action=function(a) actions[a.name]=a.run end,
}
`+string(source)+`
local result=actions.flywheel_pause({})
assert(picks==(test.choice=="pause" and 2 or 3))
if test.choice=="cancel" then assert(not result) else assert(result.ok) end
return {done=test.choice}
`)
	for _, choice := range []string{"pause", "cancel", "resume"} {
		payload, e := json.Marshal(map[string]string{"choice": choice, "id": l.task})
		l.ok(e)
		var result struct{ Done string }
		out := l.rex("do", driver, "--args", string(payload), "--json")
		if json.Unmarshal(out, &result) != nil || result.Done != choice {
			l.Fatalf("menu %s: %s", choice, out)
		}
		l.until("菜单操作 "+choice, func(s status) bool {
			return s.Gate.Paused == (choice != "resume") && s.wait() == "deliver" && s.Gate.Wait.ID == delivery
		})
	}
}
