-- Explicitly installed in the user's Rex configuration. Go owns all
-- validation, task list ordering, decision numbers and version checks.
local fw, home, server, cli = @program@, @home@, @server@, @cli@
local function call(...)
  local cmd = { "/usr/bin/env", "FW_HOME=" .. home, "REX_SERVER=" .. server }
  if cli ~= "" then table.insert(cmd, "FW_REX=" .. cli) end
  table.insert(cmd, fw)
  table.insert(cmd, "rex")
  for _, arg in ipairs({...}) do table.insert(cmd, arg) end
  local result, err = rex.exec(cmd, { timeout=60 })
  if not result then error(tostring(err),0) end
  if not result.ok then error(result.stderr ~= "" and result.stderr or "飞轮操作未完成",0) end
  return rex.json.decode(result.stdout)
end

local function pick(title, items)
  local id, why = rex.ui.pick{title=title,items=items}
  if not id and why ~= "cancelled" and why ~= "canceled" then return nil,why end
  return id
end
local function ask(title, value)
  local text, why = rex.ui.input{title=title,value=value or ""}
  if text and text:find("%S") then return text end
  return nil,why
end
local function inform(text)
  return pick(text,{{id="close",title="知道了"}})
end
-- Rex displays only a pick item's title, subtitle and detail. Each
-- proposed setting gets a row that can be opened if the text is clipped.
local function approveProject(config)
  local items={{id="edit",title="先不写，自己配置",subtitle=config.path}}
  for line in config.content:gmatch("[^\r\n]+") do
    items[#items+1]={id=tostring(#items+1),title=line,detail="预览"}
  end
  items[#items+1]={id="yes",title="确认检查并保存",subtitle=config.path}
  while true do
    local key=pick("首次设置 · "..config.root,items)
    local row=items[tonumber(key) or 0]
    if not row then return key=="yes" end
    if not pick(row.title,{{id="back",title="返回预览"}}) then return false end
  end
end
local function start(ctx)
  local text, why = ask("想做什么")
  if not text then return {reason=why} end
  local mode = pick("怎么做",call("kinds"))
  if not mode then return end
  local path = ""
  if ctx.block_id then
    local ok, v = pcall(rex.block.call,"com.superlogical.terminal","pwd",{})
    if ok and v and v.pwd then path=v.pwd end
  end
  local repo = ask("确认项目目录",path)
  if not repo then return end
  local project,begin="project","begin"
  if not call("source",repo).git then
    local yes=pick("快照包含被忽略的文件，允许交给客户端？",{
      {id="cancel",title="返回检查目录"},
      {id="folder",title="在私有目录建快照",subtitle="交付后会保留原件。"}
    })
    if yes~="folder" then return end
    project,begin="project-folder","begin-folder"
  end
  if mode=="review" then
    local author = pick("谁写的",{{id="human",title="人写的"},{id="codex",title="Codex"},{id="claude",title="Claude"},{id="agy",title="Gemini"}})
    if not author then return end
    return call(begin,repo,mode,text,author)
  end
  local config=call(project,repo)
  if config.preview and config.preview~="" then
    if not config.commands or #config.commands==0 then
      return inform("未找到检查命令，请先准备配置 " .. config.path)
    end
    if not approveProject(config) then return end
    call(project,repo,config.preview)
  end
  local r=call(begin,repo,mode,text)
  return r
end
local function menu(scope)
  local tasks=call("list",scope)
  if #tasks==0 then return inform("当前没有待办") end
  local items={}
  for _,t in ipairs(tasks) do
    table.insert(items,{id=t.id,title=t.title,subtitle=t.status,detail=t.badge})
  end
  local id, why=pick("飞轮 · "..#items.." 件",items)
  if not id then return {reason=why} end
  local t
  for _,row in ipairs(tasks) do if row.id==id then t=row end end
  if not t then return end
  local actions={}
  for _,a in ipairs(t.actions) do
    table.insert(actions,{id=a.key,title=a.title,subtitle=a.note,detail=a.badge})
  end
  if #actions==0 then return inform(t.status) end
  local key=pick(t.question,actions)
  if not key then return end
  for _,a in ipairs(t.actions) do
    if a.key==key then
      local input=""
      if a.prompt then
        input=ask(a.prompt)
        if not input then return end
      end
      if a.confirm and pick(a.confirm,{{id="cancel",title="取消"},{id="yes",title="确认"}})~="yes" then return end
      return call("act",scope,t.id,t.version,key,input)
    end
  end
end

rex.action{name="flywheel_start",title="飞轮：开一件事",run=start}
rex.action{name="flywheel_decide",title="飞轮：要我定的",run=function() return menu("waiting") end}
rex.action{name="flywheel_pause",title="飞轮：暂停或继续",run=function() return menu("pause") end}
rex.action{name="flywheel_quota",title="飞轮：额度",run=function() return menu("quota") end}

rex.set("resume.trust.fw",{command={fw,"run",rex.match.any,rex.match.any},detect=true})
rex.set("resume.trust.fw_listen",{command={fw,"listen"},detect=true})
