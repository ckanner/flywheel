-- Replay the installed actions in Rex's config checker. Only fields that
-- reach a native pick dialog count as visible. Never execute a command.
local start, scenario, answered, wrote, opened, inspected
local text = "[git]\nfrom = \"main\"\n\n[check.go]\nrun = \"go test ./...\"\n[check.node]\nrun = \"npm test\"\n"
local function reply(args)
  local i = 1
  while args[i] and args[i]~="rex" do i=i+1 end
  local k = args[i+1]
  if k=="kinds" then return {{id="build",title="做出来"}} end
  if k=="source" then return {git=scenario~="folder"} end
  if k=="project" then
    if args[i+3] then
      assert(scenario=="approve" and args[i+3]=="digest" and answered and not wrote)
      wrote=true
      return {}
    end
    return {root="/lab",path="/store/project.toml",preview="digest",
            commands={"go test ./...", "npm test"},content=text}
  end
  assert(k=="begin" and wrote and not opened)
  opened=true
  return {}
end
local function choose(p)
  if p.title=="怎么做" then return "build" end
  if p.title=='run = "npm test"' then
    assert(inspected and p.items[1].id=="back")
    return "back"
  end
  local lines={p.title}
  for _,v in ipairs(p.items) do
    for _,k in ipairs({"title","subtitle","detail"}) do
      if v[k] then table.insert(lines,v[k]) end
    end
  end
  local function visible(s)
    assert(string.find(table.concat(lines,"\n"),s,1,true),"not shown by Rex: "..s)
  end
  answered=true
  if scenario=="folder" then
    visible("被忽略的文件")
    visible("客户端")
    visible("保留原件")
    assert(p.items[1].id=="cancel")
    return "cancel"
  end
  visible("/store/project.toml")
  for line in string.gmatch(text,"[^\r\n]+") do visible(line) end
  assert(p.items[1].id=="edit" and p.items[#p.items].id=="yes")
  if scenario=="approve" then
    if inspected then return "yes" end
    inspected=true
    for _,v in ipairs(p.items) do
      if v.title=='run = "npm test"' then return v.id end
    end
    error("missing command row")
  end
  if scenario=="edit" then return "edit" end
  return nil,"cancelled"
end
do
  local rex={
    action=function(a) if a.name=="flywheel_start" then start=a.run end end,
    exec=function(cmd) return {ok=true,stdout=reply(cmd)} end,
    json={decode=function(x) return x end},
    ui={pick=choose,input=function(p) return p.title=="想做什么" and "练习" or "/lab" end},
    set=function() end,match={},
  }
  -- installed module
end
for _,s in ipairs({"folder","cancel","edit","approve"}) do
  scenario,answered,wrote,opened=s,false,false,false
  start({})
  assert(answered and wrote==(s=="approve") and opened==wrote)
end
