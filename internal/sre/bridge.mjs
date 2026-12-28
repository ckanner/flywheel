// This module runs in the operator's process tree. No model ever receives a
// plugin object, command line, lease capability, or unrestricted MCP endpoint.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { createHash } from 'node:crypto'
import { isDeepStrictEqual } from 'node:util'

const request = JSON.parse(readFileSync(0, 'utf8'))
const { op, config, input } = request
const plugin = name => import(pathToFileURL(join(config.Plugin, 'lib', name + '.js')).href)
const send = data => process.stdout.write(JSON.stringify(data) + '\n')
const pkg = JSON.parse(readFileSync(join(config.Plugin,'package.json'), 'utf8'))
if (pkg.name !== 'dsh-plugin-alert-triage') throw Error('wrong provider')
const { redactValue } = await plugin('redact')
const { shouldAutoTriggerEpisode } = await plugin('orchestrator')
const eligible = (episode, now) => shouldAutoTriggerEpisode(episode, {
  autoTrigger: true, freshnessWindowMinutes: 15,
}, now)
const allowed = ['grafana_query_metrics','grafana_query_logs','alert_get_context','feishu_get_thread_messages']
const proof = value => send(redactValue(value))
const build = () => {
  const h = createHash('sha256')
  for (const name of ['config','context-prefetch','facts-prefetch','guard','orchestrator','tools','types','hub-client','mcp','redact','secrets','grafana','ws-client']) {
    h.update(name).update(readFileSync(join(config.Plugin, 'lib', name+'.js')))
  }
  return h.digest('hex')
}
async function trusted() {
  const { resolveConfig } = await plugin('config')
  const { SecretResolver } = await plugin('secrets')
  const { StateStore } = await plugin('state-store')
  const { HubClient } = await plugin('hub-client')
  const { GrafanaClient } = await plugin('grafana')
  const options = config.Settings ? JSON.parse(readFileSync(config.Settings,'utf8')) : {}
  const settings = resolveConfig({...options, workspacePath: config.Workspace, stateDir: config.State, autoTrigger:false, autoCreateIssue:false})
  for (const [endpoint,protocol] of [[settings.hubUrl,'wss:'],[settings.hubHttpUrl,'https:']]) {
    const u=new URL(endpoint)
    if (u.username || u.password || u.protocol!==protocol && !['localhost','127.0.0.1','[::1]'].includes(u.hostname)) throw Error('insecure endpoint')
  }
  const secrets = new SecretResolver({sopsSecretPath:settings.sopsSecretPath,hubClientTokenEnv:settings.hubClientTokenEnv,siteUrls:settings.grafanaSiteUrls})
  const stateStore = new StateStore(config.State)
  const hub = new HubClient({hubUrl:settings.hubUrl, hubHttpUrl:settings.hubHttpUrl,secrets,stateStore})
  const grafana = new GrafanaClient({secrets})
  return {settings,secrets,stateStore,hub,grafana}
}
async function query(q, clients) {
  if (!allowed.includes(q.name)) throw Error('not a read tool')
  const { createTriageTools } = await plugin('tools')
  const { createMcpServer } = await plugin('mcp')
  let args=q.args
  let getBoundContext
  if (q.name==='feishu_get_thread_messages') {
    const {threadId,chatId,episodeId,limit}=q.args
    if (!threadId || !chatId || !episodeId) throw Error('thread is not bound')
    getBoundContext=()=>({episodeId,threadContext:{chatId,threadId}})
    args={limit}
  }
  const tools = createTriageTools({settings:clients.settings,hubClient:clients.hub,grafanaClient:clients.grafana,stateStore:clients.stateStore,getBoundContext})
    .filter(t => t.name === q.name)
  const server = createMcpServer({tools})
  const response = await server.handleMessage({jsonrpc:'2.0',id:1,method:'tools/call',params:{name:q.name,arguments:args}},AbortSignal.timeout(23000))
  if (response?.error || !response?.result || response.result.isError) throw Error('query unavailable')
  return response.result.structuredContent
}
async function source({settings,secrets}) {
  const {openWebSocket}=await plugin('ws-client')
  const url=new URL(settings.hubUrl)
  url.searchParams.set('after_seq',String(input.seq))
  url.searchParams.set('boot_id',input.boot)
  const token=await secrets.getHubClientToken(AbortSignal.timeout(10000))
  const headers=token?{Authorization:'Bearer '+token}:{}
  if(input.issueToken){
    if(!token || token===input.issueToken)throw Error('missing isolated credential')
    if(url.username || url.password || url.hash || url.pathname!=='/v1/ws' ||
       (url.protocol!=='wss:' && !(url.protocol==='ws:' && ['127.0.0.1','[::1]'].includes(url.hostname))))throw Error('invalid combined endpoint')
    url.searchParams.set('github_issues','1')
    headers['X-Issue-Token']=input.issueToken
  }
  const ws=await openWebSocket({url:url.href,headers,
   onMessage(line) {
     const f=JSON.parse(line)
     if (f.type==='hello') {send({type:f.type,boot:f.bootId,latest:f.latestSeq});return}
     const event={boot:f.bootId,seq:f.seq,type:f.type}
     if (f.type==='episode.event') {
       const e=f.episode
       Object.assign(event,{id:e.episodeId,kind:f.eventKind,chat:e.chatId,root:e.cardMessageId,eligible:eligible(e,Date.now()),resolved:e.status==='resolved',
         identity:e.episodeId+'|'+f.eventKind+'|'+(e.version??e.lastUpdatedAtMs??f.seq),payload:redactValue(e)})
     } else if (f.type==='thread.reply') {
       Object.assign(event,{id:f.episodeId,threadId:f.threadId,chat:f.chatId,root:f.rootMessageId,kind:f.channel,payload:redactValue(f.messages),identity:f.rootMessageId+'|'+f.messages.map(m=>m.messageId).join('|')})
     } else if (f.type==='github.issue') {
       Object.assign(event,{id:f.url,identity:f.deliveryId,payload:{url:f.url}})
     }
     send(event)
   }})
  await ws.closed
}
async function main() {
  if(op==='version')return send({version:pkg.version,build:build(),tools:allowed})
  if(op==='gate')return send({eligible:eligible(input.episode,input.now)})
  if(op==='guard'){
    const {evaluateShellCommand}=await plugin('guard')
    return send({allowed:evaluateShellCommand(input.command,'read-only').allowed===true})
  }
  if(op==='context'){
    const {prefetchAlertContext}=await plugin('context-prefetch')
    return proof(prefetchAlertContext(input.episode,{workspacePath:config.Workspace}))
  }
  if(op==='validate'){
    const {validateAnalysisV2}=await plugin('types')
    return proof(validateAnalysisV2(input))
  }
  const clients=await trusted()
  if(op==='query')return proof(await query(input,clients))
  if(op==='facts'){
    const {prefetchFacts}=await plugin('facts-prefetch')
    return proof(await prefetchFacts({grafana:clients.grafana,workspacePath:config.Workspace,records:input.history??{},budgetMs:22000},input.episode))
  }
  if(op==='stream')return source(clients)
  const {hub}=clients
  const signal=AbortSignal.timeout(15000)
  if(op==='receipt'){
    const {episodeId,chatId,cardMessageId,claimedBy,triageState,analysis}=await hub.getEpisode(input.id,signal)
    return proof({episodeId,chatId,cardMessageId,claimedBy,triageState,analysis})
  }
  if(op==='claim')return send(await hub.claimEpisode(input.id,input.body,signal))
  if(op==='renew')return send(await hub.heartbeatEpisode(input.id,input.body,signal))
  if(op==='complete'){
    const {validateAnalysisV2}=await plugin('types')
    const analysis=redactValue(validateAnalysisV2(input.body.analysis))
    if(!isDeepStrictEqual(analysis,input.expected)) throw Error('analysis projection changed')
    return send(await hub.completeEpisode(input.id,{...input.body,analysis},signal))
  }
  throw Error('unsupported operation')
}
try {await main()} catch(e) {
  process.stderr.write([404,409].includes(e?.status)?'claim unavailable':'operation unavailable')
  process.exitCode=[404,409].includes(e?.status)?9:1
}
