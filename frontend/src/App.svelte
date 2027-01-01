<script lang="ts">
 import { onMount, onDestroy, tick } from 'svelte';
 import MarkdownIt from 'markdown-it';
 type Hljs=typeof import('highlight.js/lib/common').default; type TerminalCtor=typeof import('@xterm/xterm').Terminal; type FitCtor=typeof import('@xterm/addon-fit').FitAddon;
 let hljs=$state<Hljs|undefined>(); let TerminalClass:TerminalCtor|undefined; let FitClass:FitCtor|undefined; let highlightLoading:Promise<void>|undefined; let terminalLoading:Promise<void>|undefined;
 function ensureHighlight(){return highlightLoading ||= Promise.all([import('highlight.js/lib/common'),import('highlight.js/styles/github-dark.css')]).then(([mod])=>{hljs=mod.default})}
 function ensureTerminal(){if(TerminalClass&&FitClass)return Promise.resolve();return terminalLoading ||= Promise.all([import('@xterm/xterm'),import('@xterm/addon-fit'),import('@xterm/xterm/css/xterm.css')]).then(([x,f])=>{TerminalClass=x.Terminal;FitClass=f.FitAddon})}

 const markdown=new MarkdownIt({
  html:false,
  linkify:false,
  breaks:false
 });

 // Do not load remote images or navigate to external pages.
 markdown.renderer.rules.image=(tokens,idx)=>
  markdown.utils.escapeHtml(tokens[idx].content);
 markdown.renderer.rules.link_open=()=>'<span class="markdown-link">';
 markdown.renderer.rules.link_close=()=>'</span>';

 const markdownCache=new Map<string,string>();
 function renderMarkdown(content:string){
  const cached=markdownCache.get(content);if(cached!==undefined)return cached;
  const rendered=markdown.render(content);if(markdownCache.size>300)markdownCache.clear();markdownCache.set(content,rendered);return rendered;
 }

 import { Events } from '@wailsio/runtime';
 import './app.css';
 import {Workspace,toolKind,layoutRects,layoutHandles,splitHandleBounds,RETENTION_MS,type Pane,type Axis,type LayoutNode} from './lib/workspace';
 import * as Desktop from '../bindings/github.com/featheragent/featheragent/internal/desktop/backend'; type Session={ID:string;WorkingDir:string;Title?:string;CreatedAt:string};

 type Msg={role:string;content?:string;tool_calls?:{id:string;name:string;arguments:string}[];tool_call_id?:string;name?:string;
  streaming?:boolean;
  startedAt?:number;
  duration?:number;
  manualExpanded?:boolean;
  goalKey?:string;
  goalReport?:boolean;
  goalVerdict?:{round:number;report:string;completed:boolean;accepted:boolean;feedback:string;error:string;pending:boolean};
 };
 type Inter={ID:string;Kind:string;ToolName:string;Reason:string;Arguments?:string;Questions:{Question:string;Options:string[]}[]};
 let workspace=$state.raw(new Workspace()); let host=$state<HTMLElement>(); let rects=$state<Record<string,{x:number;y:number;width:number;height:number}>>(layoutRects(new Workspace().root,1200,700));let layoutWidth=1200;let layoutHeight=700; let maximized=$state(''); let paneOrder=$state<string[]>([]);let visiblePanes=$state<Pane[]>([{id:'chat',kind:'chat',title:'Conversation',content:'',status:'running',protected:true}]); let resizeObs:ResizeObserver|null=null; let terminals=new Map<string,{term:InstanceType<TerminalCtor>;fit:InstanceType<FitCtor>;offData:()=>void}>(); let terminalEvents:(()=>void)[]=[];let toolMeta:Record<string,any>={}; let timer:ReturnType<typeof setInterval>;let computerUseCalls=$state<Record<string,{action:string;sessionID:string}>>({});let computerUseScreenshot=$state(false);let computerUseStopping=$state(false);
 let handles=$derived.by(()=>{
    void rects;
    return layoutHandles(workspace.root,layoutWidth,layoutHeight);
 });
 function relayout(){if(host){if(host.clientWidth>0&&host.clientHeight>0){workspace.setViewport(host.clientWidth,host.clientHeight);layoutWidth=host.clientWidth;layoutHeight=host.clientHeight;}rects=layoutRects(workspace.root,layoutWidth,layoutHeight);if(maximized&&!workspace.panes.some(p=>p.id===maximized))maximized=''}}
 function publishPanes(){visiblePanes=[...workspace.panes]}
 function publishSession(){sessions=[...sessions]}
 function syncPane(id:string,patch:Partial<Pane>){const p=workspace.findPane(id);if(!p)return;if(p.status!=='running'){if(patch.status!==undefined&&patch.status!==p.status)return;if('content' in patch||'title' in patch)return}Object.assign(p,patch);publishPanes();rects=layoutRects(workspace.root,layoutWidth,layoutHeight)}
 function addTool(id:string,name:string,content='',status:Pane['status']='running',extra:Partial<Pane>={}){workspace.add({id,kind:toolKind(name),title:name||'Tool',content,status,...extra});paneOrder=[...paneOrder,id];publishPanes();relayout();rects=layoutRects(workspace.root,layoutWidth,layoutHeight)}
 function statusLabel(status:Pane['status']){return status==='complete'?'Completed':status==='failed'?'Failed':status==='cancelled'?'Cancelled':'Running'}
 async function emergencyStopComputerUse(){if(computerUseStopping)return;computerUseStopping=true;const calls=computerUseCalls;computerUseCalls={};computerUseScreenshot=false;try{const sessionIDs=[...new Set(Object.values(calls).map(x=>x.sessionID).filter(Boolean))];const stopped=await Promise.allSettled(sessionIDs.map(id=>Desktop.EmergencyStopComputerUse(id)));const failure=stopped.find((result):result is PromiseRejectedResult=>result.status==='rejected');if(failure)error=String(failure.reason);else notice='Computer Use stopped'}catch(e){error=String(e)}finally{computerUseStopping=false}}
 function toolPaneAllowed(name:string){return !!name&&!['process','session_search','todo','ask_user','load_tool'].includes(name)}
 function settleRunningPanes(status:Exclude<Pane['status'],'running'>){const now=Date.now();for(const p of [...workspace.panes,...workspace.queue])if(p.status==='running'&&!p.protected&&!p.subagent&&p.id!=='chat'&&p.id!=='todo'&&p.kind!=='personal-terminal'&&(!p.content||p.content==='Running…'))p.content=statusLabel(status);workspace.settleRunning(status,now);workspace.panes=[...workspace.panes];publishPanes();relayout()}
 function settleSubagentPanes(agentID:string,status:Exclude<Pane['status'],'running'>){if(!agentID)return;const prefix=JSON.stringify([agentID]).slice(0,-1)+',';const now=Date.now();let panesChanged=false,chatChanged=false;for(const p of [...workspace.panes,...workspace.queue]){if(!p.subagent||p.status!=='running'||!p.id.startsWith(prefix))continue;if(!p.content||p.content==='Running…')workspace.update(p.id,{content:statusLabel(status)});if(status==='cancelled')workspace.cancel(p.id,now);else workspace.finish(p.id,status==='failed',now);panesChanged=true}messages=messages.map(m=>{if(m.role==='tool'&&m.content==='Running…'&&String(m.tool_call_id||'').startsWith(prefix)){chatChanged=true;return {...m,content:statusLabel(status)}}return m});if(panesChanged){workspace.panes=[...workspace.panes];publishPanes();relayout()}if(chatChanged)scroll()}
 function settleToolMessages(status:Exclude<Pane['status'],'running'>){const label=statusLabel(status);let changed=false;messages=messages.map(m=>{if(m.role==='tool'&&m.content==='Running…'){changed=true;return {...m,content:label}}return m});if(changed)scroll()}

 async function openPersonalTerminal(){const id=`personal-${crypto.randomUUID()}`;const sessionID=current?.ID||'';let processID='';try{if(workspace.panes.length>=workspace.max&&!workspace.panes.some(p=>p.id!=='chat'&&p.id!=='todo'&&!p.protected&&!p.pinned&&p.status!=='running')){error='No pane capacity for another personal terminal';return}processID=await Desktop.StartPersonalTerminal(100,30);await ensureTerminal();if(sessionID!==(current?.ID||'')){await Desktop.StopPersonalTerminal(processID);return}workspace.add({id,kind:'personal-terminal',title:'Terminal',content:processID,status:'running',protected:true,pinned:true});paneOrder=[...paneOrder,id];publishPanes();relayout()}catch(e){if(processID)Desktop.StopPersonalTerminal(processID).catch(()=>{});error=String(e)}}
 let terminalStopRequests=new Map<string,Promise<void>>();
 function stopTerminalProcess(processID:string){const pending=terminalStopRequests.get(processID);if(pending)return pending;let call:Promise<void>;try{call=Promise.resolve(Desktop.StopPersonalTerminal(processID))}catch(e){call=Promise.reject(e)}const request=call.finally(()=>{if(terminalStopRequests.get(processID)===request)terminalStopRequests.delete(processID)});terminalStopRequests.set(processID,request);return request}
 async function stopSessionTerminals(){const processIDs=new Set([...workspace.panes,...workspace.queue].filter(p=>p.kind==='personal-terminal'&&p.content).map(p=>p.content));for(const terminal of terminals.values()){terminal.offData();terminal.term.dispose()}terminals.clear();const stopped=await Promise.allSettled([...processIDs].map(processID=>stopTerminalProcess(processID)));const failure=stopped.find((result):result is PromiseRejectedResult=>result.status==='rejected');return failure?`Could not stop the previous session terminal: ${String(failure.reason)}`:''}
 function mountPersonalTerminal(el:HTMLElement,id:string){if(terminals.has(id))return;const p=workspace.findPane(id);if(!p)return;const processID=p.content;const mount=()=>{if(!workspace.findPane(id)||terminals.has(id)||!TerminalClass||!FitClass)return;const term=new TerminalClass({convertEol:true,cursorBlink:true,scrollback:5000,theme:{background:'#10171d',foreground:'#dce6ed',cursor:'#48d9e8',selectionBackground:'#28535a'}});const fit=new FitClass();term.loadAddon(fit);term.open(el);try{fit.fit()}catch{};const onData=term.onData(data=>Desktop.WritePersonalTerminal(processID,data).catch(e=>error=String(e)));const observer=typeof ResizeObserver!=='undefined'?new ResizeObserver(()=>{requestAnimationFrame(()=>{try{fit.fit();Desktop.ResizePersonalTerminal(processID,term.cols,term.rows).catch(()=>{})}catch{}})}):null;observer?.observe(el);terminals.set(id,{term,fit,offData:()=>{onData.dispose();observer?.disconnect()}});term.focus();Desktop.ResizePersonalTerminal(processID,term.cols,term.rows).catch(()=>{})};if(TerminalClass&&FitClass)mount();else ensureTerminal().then(mount).catch(e=>error=String(e))}
 function closePersonalTerminal(id:string){const p=workspace.findPane(id);if(p)Desktop.StopPersonalTerminal(p.content).catch(e=>error=String(e));const t=terminals.get(id);if(t){t.offData();t.term.dispose();terminals.delete(id)}workspace.remove(id);paneOrder=workspace.panes.map(x=>x.id);publishPanes();relayout();fitTerminals()}
 async function copyTerminalSelection(id:string){const t=terminals.get(id);const text=t?.term.getSelection();if(text)await navigator.clipboard?.writeText(text)}
 async function pasteTerminal(id:string){const text=await navigator.clipboard?.readText();if(text)terminals.get(id)?.term.paste(text)}
 function setSplitRatio(id:string,delta:number){const element=host;if(!element)return;const bounds=splitHandleBounds(workspace.root,id,element.clientWidth,element.clientHeight);if(!bounds)return;const extent=bounds.node.axis==='horizontal'?bounds.width:bounds.height;const minimum=bounds.node.axis==='horizontal'?160:120;const min=Math.min(minimum,extent/2);const max=extent-min;const current=extent*bounds.node.ratio;bounds.node.ratio=Math.max(min,Math.min(max,current+delta))/extent;workspace.root={...workspace.root};relayout();fitTerminals()}
 function resizeKeydown(id:string,e:KeyboardEvent){const element=host;if(!element)return;const bounds=splitHandleBounds(workspace.root,id,element.clientWidth,element.clientHeight);if(!bounds)return;const horizontal=bounds.node.axis==='horizontal';const key=horizontal?(e.key==='ArrowLeft'?-1:e.key==='ArrowRight'?1:0):(e.key==='ArrowUp'?-1:e.key==='ArrowDown'?1:0);if(!key)return;e.preventDefault();setSplitRatio(id,key*(e.shiftKey?50:10))}
 function resize(id:string,e:PointerEvent){const element=host;if(!element)return;e.preventDefault();e.stopPropagation();const bounds=splitHandleBounds(workspace.root,id,element.clientWidth,element.clientHeight);if(!bounds)return;const {node}=bounds;const handle=e.currentTarget as HTMLElement;const axis=node.axis;const start=axis==='horizontal'?e.clientX-element.getBoundingClientRect().left:e.clientY-element.getBoundingClientRect().top;const parentOrigin=axis==='horizontal'?bounds.x:bounds.y;const startExtent=axis==='horizontal'?bounds.width:bounds.height;const startSplit=parentOrigin+startExtent*node.ratio;try{handle.setPointerCapture(e.pointerId)}catch{}document.body.classList.add('resizing-pane');const move=(ev:PointerEvent)=>{const live=splitHandleBounds(workspace.root,id,element.clientWidth,element.clientHeight);if(!live)return;const extent=axis==='horizontal'?live.width:live.height;const minimum=axis==='horizontal'?160:120;const pointer=(axis==='horizontal'?ev.clientX-element.getBoundingClientRect().left:ev.clientY-element.getBoundingClientRect().top);const delta=pointer-start;const min=Math.min(minimum,extent/2);const max=extent-min;const parentExtent=axis==='horizontal'?live.width:live.height;const localSplit=startSplit+delta-parentOrigin;const clamped=Math.max(min,Math.min(max,localSplit));live.node.ratio=clamped/parentExtent;workspace.root={...workspace.root};relayout();fitTerminals()};const stop=()=>{window.removeEventListener('pointermove',move);window.removeEventListener('pointerup',stop);window.removeEventListener('pointercancel',stop);try{if(handle.hasPointerCapture(e.pointerId))handle.releasePointerCapture(e.pointerId)}catch{}document.body.classList.remove('resizing-pane')};window.addEventListener('pointermove',move);window.addEventListener('pointerup',stop,{once:true});window.addEventListener('pointercancel',stop,{once:true})}
 function fitTerminals(){requestAnimationFrame(()=>{for(const [id,t] of terminals){try{t.fit.fit();const p=workspace.findPane(id);if(p)Desktop.ResizePersonalTerminal(p.content,t.term.cols,t.term.rows).catch(()=>{})}catch{}}})}
 function movePane(id:string,dir:-1|1){workspace.move(id,dir);paneOrder=workspace.panes.map(p=>p.id);relayout()}
 function toggleMax(id:string){maximized=maximized===id?'':id}

 type Slash={name:string;description:string;usage?:string};let slashCommands=$state<Slash[]>([]);let paletteOpen=$state(false);let paletteIndex=$state(0);let config:any=$state(null);let settingsOpen=$state(false);let settingsScope=$state<any>('project');let settingsDraft:any=$state(null);let settingsSaved:any=$state(null);let settingsError=$state('');let settingsCategory=$state('General');let advancedOpen=$state(false);let discardPending=$state(false);let pendingScope='';let providerName=$state('');let profileName=$state('');let mcpName=$state('');let goal=$state<any>(null);let goalDetailsOpen=$state(false);let newSessionOpen=$state(false);let newDir=$state('');let recentDirs=$state<string[]>([]);let directoryError=$state('');let configBusy=$state(false);let slashValue=$state('');let sessions=$state<Session[]>([]);let current=$state<Session|null>(null);let sessionQuery=$state('');let usageStats=$state<any>(null);let usageError=$state('');let usageOpen=$state(false);let usageLoading=$state(false);let usageSession='';let contextUsage=$state<any>(null);let workspaceSession='';let lastSequence=0;let messages=$state<Msg[]>([]);let interactions=$state<Inter[]>([]);let input=$state('');let connected=$state(false);let busy=$state(false);let cancelling=$state(false);let error=$state('');let notice=$state('');let activeTurn='';let bottom=$state<HTMLDivElement>();let followScroll=true;let scrollFrame=0;let historyRequest=0;let completionHandled=false;let olderOffset=0;let hasOlder=$state(false);let loadingOlder=$state(false);let historySession="";let transcriptContext=$state(false);let transcriptSearchResults=$state<any[]>([]);let transcriptSearchLoading=$state(false);let transcriptSearchError=$state('');let transcriptSearchStaleId=0;
 function sessionLabel(s:Session){return s.Title?.trim()||(s.ID==='new'?'New conversation':s.WorkingDir.split('/').filter(Boolean).at(-1)||'Workspace')}
 let newSessionDialog=$state<HTMLDialogElement>();let settingsDialog=$state<HTMLDialogElement>();let dialogReturnFocus:HTMLElement|null=null;let discardReturnFocus:HTMLElement|null=null;let activeDialog:HTMLDialogElement|null=null;
 function focusableInDialog(dialog:HTMLDialogElement){const root=dialog.querySelector('.discard-confirm')||dialog;return [...root.querySelectorAll<HTMLElement>('a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])')].filter(el=>!el.hidden&&el.getAttribute('aria-hidden')!=='true')}
 function containDialogFocus(event:KeyboardEvent){const dialog=activeDialog;if(!dialog)return;const confirmation=dialog.querySelector('.discard-confirm');if(event.key==='Escape'){event.preventDefault();if(dialog===newSessionDialog)newSessionOpen=false;else if(confirmation)keepEditing();else closeSettings();return}if(event.key!=='Tab')return;const items=focusableInDialog(dialog);if(!items.length){event.preventDefault();dialog.focus();return}const first=items[0],last=items[items.length-1],root=confirmation||dialog;if(event.shiftKey&&(document.activeElement===first||!root.contains(document.activeElement))){event.preventDefault();last.focus()}else if(!event.shiftKey&&(document.activeElement===last||!root.contains(document.activeElement))){event.preventDefault();first.focus()}}
 function rememberDialogReturnFocus(){if(activeDialog)return;const focused=document.activeElement;if(focused instanceof HTMLElement&&focused!==document.body&&focused!==document.documentElement)dialogReturnFocus=focused}
 function restoreDialogFocus(target:HTMLElement|null){if(target?.isConnected){target.focus();return}const fallback=document.querySelector<HTMLElement>('.workspace')||document.querySelector<HTMLElement>('.shell .new-session')||document.querySelector<HTMLElement>('.shell button, .shell input, .shell textarea, .shell select');fallback?.focus()}
 function mountModal(dialog:HTMLDialogElement){if(activeDialog===dialog)return;if(activeDialog)unmountModal(activeDialog,true);else if(!dialogReturnFocus)rememberDialogReturnFocus();activeDialog=dialog;document.addEventListener('keydown',containDialogFocus);void tick().then(()=>{if(activeDialog===dialog)(focusableInDialog(dialog)[0]||dialog).focus()})}
 function unmountModal(dialog:HTMLDialogElement,keepReturnFocus=false){if(activeDialog!==dialog)return;document.removeEventListener('keydown',containDialogFocus);activeDialog=null;const target=dialogReturnFocus;if(!keepReturnFocus)dialogReturnFocus=null;void tick().then(()=>{if(!activeDialog)restoreDialogFocus(target)})}
 function modalFocus(dialog:HTMLDialogElement){mountModal(dialog);return{destroy(){unmountModal(dialog)}}}
 function focusDiscardConfirmation(){void tick().then(()=>{if(activeDialog===settingsDialog&&discardPending)focusableInDialog(settingsDialog)[0]?.focus()})}
 function showDiscardConfirmation(){if(!discardPending){const focused=document.activeElement;discardReturnFocus=focused instanceof HTMLElement&&settingsDialog?.contains(focused)?focused:null}discardPending=true;focusDiscardConfirmation()}
 function keepEditing(){discardPending=false;pendingScope='';const target=discardReturnFocus;discardReturnFocus=null;void tick().then(()=>{if(activeDialog===settingsDialog&&target?.isConnected)target.focus()})}
 function openSettings(scope?:string){rememberDialogReturnFocus();if(scope)settingsScope=scope;settingsOpen=true;loadSettings()}
 // TranscriptResult represents a match from cross-session transcript search.
 // CancellablePromise exposes the Wails runtime cancel hook so in-flight
 // transcript searches are aborted when the query changes.
 type TranscriptResult={sessionID:string;recordID:string;type:string;snippet:string;createdAt?:string};
 let transcriptResults=$state<TranscriptResult[]>([]);
 let transcriptLoading=$state(false);
 let transcriptError=$state('');
 let transcriptStaleId=0;
 let transcriptDebounceTimer:ReturnType<typeof setTimeout>|null=null;
 let transcriptSearchCancel:(()=>void)|null=null;
 // visibleSessions merges metadata filtering with transcript search results.
 function visibleSessions(){
  const q=sessionQuery.trim().toLowerCase();
  if(transcriptResults.length>0&&!q){
   return sessions.filter(s=>{
    const hasMatch=transcriptResults.some(r=>r.sessionID===s.ID);
    const metaMatch=!q||`${sessionLabel(s)} ${s.WorkingDir} ${s.ID}`.toLowerCase().includes(q);
    return hasMatch||metaMatch;
   });
  }
  return sessions.filter(s=>!q||`${sessionLabel(s)} ${s.WorkingDir} ${s.ID}`.toLowerCase().includes(q));
 }
 function cancelTranscriptSearch(){
  if(transcriptSearchCancel){try{transcriptSearchCancel()}catch{}transcriptSearchCancel=null}
 }
 // navigateToMatch opens the matching session and retrieves the matching
 // message context through a single bounded history page, then scrolls the
 // conversation directly to the matched message. Full histories are never
 // loaded; pagination above the match stays available through hasOlder.
 async function navigateToMatch(result:TranscriptResult){
  transcriptContext=false;
  if(!result.sessionID||!result.recordID)return;
  const request=historyRequest;
  try{
   await open(result.sessionID,{keepRequest:true});
   if(request!==historyRequest)return;
   const page=await Desktop.HistoryAroundRecord(result.sessionID,result.recordID,8);
   if(request!==historyRequest||current?.ID!==result.sessionID)return;
   const restored=historyMessages(page?.Records||[]);
   if(!restored.length)return;
   transcriptContext=true;
   // olderOffset marks the transcript offset where the loaded window starts;
   // 'load older' pages backwards from it, so messages above the match stay
   // reachable no matter where the match sits in the transcript.
   const windowStart=page?.Offset||0;
   olderOffset=windowStart;hasOlder=windowStart>0;
   const matchIndex=restored.findIndex(m=>!!m.content&&result.snippet.length>0&&String(m.content).includes(result.snippet.slice(0,40)));
   if(matchIndex<0){
    // Fall back to showing the bounded window; the match record itself may be
    // a tool result the conversation view renders as a pane.
    messages=[...restored];
    return;
   }
   messages=[...restored];
   await tick();
   const el=host?.querySelector('.chat-pane .pane-content') as HTMLElement|null;
   const target=el?.querySelectorAll('.pane-line')[matchIndex] as HTMLElement|null;
   if(target)target.scrollIntoView({behavior:'auto',block:'center'});
  }catch(e){if(request===historyRequest)error=String(e)}
 }
 async function returnToLatestMessages(){const id=current?.ID;if(!id)return;transcriptContext=false;await open(id);if(current?.ID===id)await reloadHistory()}
 function debounceTranscriptSearch(query:string){
  if(transcriptDebounceTimer){clearTimeout(transcriptDebounceTimer);transcriptDebounceTimer=null}
  cancelTranscriptSearch();
  const trimmed=query.trim();
  if(!trimmed){transcriptStaleId++;transcriptResults=[];transcriptLoading=false;transcriptError='';return}
  const staleId=++transcriptStaleId;
  transcriptLoading=true;transcriptError='';
  transcriptDebounceTimer=setTimeout(async()=>{
   if(staleId!==transcriptStaleId)return;
   const promise=Desktop.SearchAllScopes(trimmed,20);
   transcriptSearchCancel=()=>{try{promise.cancel()}catch{}};
   try{
    const results=await promise;
    if(staleId!==transcriptStaleId)return;
    transcriptResults=(results||[]).map((r:any)=>({sessionID:r.SessionID||'',recordID:r.RecordID||'',type:r.Type||'',snippet:r.Snippet||'',createdAt:r.At||''})) as TranscriptResult[];
    transcriptLoading=false;
   }catch(e){
    if(staleId!==transcriptStaleId)return;
    transcriptError=String(e);
    transcriptLoading=false;
   }finally{
    if(staleId===transcriptStaleId)transcriptSearchCancel=null;
   }
  },350);
 }
 function formatTokens(value:number){if(!Number.isFinite(value)||value<0)return '—';if(value<1000)return String(value);const units=['k','M','B','T'];let n=value,unit=-1;while(n>=1000&&unit<units.length-1){n/=1000;unit++}return `${Number(n.toPrecision(3))}${units[unit]}`}
 async function loadUsage(){const id=current?.ID;if(!id)return;usageOpen=true;usageLoading=true;usageSession=id;usageStats=null;usageError='';const request=historyRequest;try{const usage=await Desktop.Usage();if(current?.ID!==id||request!==historyRequest)return;usageStats=usage?.length?usage:null}catch(e){if(current?.ID===id&&request===historyRequest)usageError=String(e)}finally{if(current?.ID===id&&request===historyRequest)usageLoading=false}}
 function loadUsageIfOpen(){if(usageOpen&&current?.ID)void loadUsage()}
  function usageTotals(){const records=(usageStats||[]).filter((r:any)=>r.Type!=='rtk');const sum=(key:string)=>records.reduce((n:number,r:any)=>n+(Number(r[key])||0),0);const cachedKnown=records.some((r:any)=>r.CachedKnown);const cacheCreationKnown=records.some((r:any)=>r.CacheCreationKnown);const reasoningKnown=records.some((r:any)=>r.ReasoningKnown);const costs=records.filter((r:any)=>typeof r.CostUSD==='number');const cost=costs.length?costs.reduce((n:number,r:any)=>n+r.CostUSD,0):null;const providerCosts=records.filter((r:any)=>typeof r.ProviderCostUSD==='number');const providerCost=providerCosts.length?providerCosts.reduce((n:number,r:any)=>n+r.ProviderCostUSD,0):null;const savingRecords=records.filter((r:any)=>typeof r.EstimatedCacheSavingsUSD==='number');const cacheSavings=savingRecords.length?savingRecords.reduce((n:number,r:any)=>n+r.EstimatedCacheSavingsUSD,0):null;const preserveRecords=records.filter((r:any)=>typeof r.EstimatedPreserveCostUSD==='number');const cachePreserve=preserveRecords.length?preserveRecords.reduce((n:number,r:any)=>n+r.EstimatedPreserveCostUSD,0):null;const rebuildRecords=records.filter((r:any)=>typeof r.EstimatedRebuildCostUSD==='number');const cacheRebuild=rebuildRecords.length?rebuildRecords.reduce((n:number,r:any)=>n+r.EstimatedRebuildCostUSD,0):null;const keepaliveNet=records.filter((r:any)=>typeof r.EstimatedNetKeepaliveSavingsUSD==='number').reduce((n:number,r:any)=>n+r.EstimatedNetKeepaliveSavingsUSD,0);const keepaliveCalls=records.filter((r:any)=>r.Category==='cache-keepalive').length;const confidenceRecords=records.filter((r:any)=>r.CachedKnown||r.Reported);const confidence=confidenceRecords.length?confidenceRecords.reduce((n:number,r:any)=>n+(Number(r.CacheDecisionConfidence)||0),0)/confidenceRecords.length:null;const rtk=(usageStats||[]).filter((r:any)=>r.Type==='rtk').reduce((n:number,r:any)=>n+(Number(r.SavedTokens)||0),0);const input=sum('InputTokens');const cached=sum('CachedTokens');const cacheCreation=sum('CacheCreationTokens');return {input,output:sum('OutputTokens'),cached,cacheCreation,cacheCreationKnown,uncached:Math.max(0,input-cached-cacheCreation),reasoning:sum('ReasoningTokens'),cachedKnown,reasoningKnown,cost,providerCost,cacheSavings,cachePreserve,cacheRebuild,keepaliveCalls,keepaliveNet,confidence,rtk,hit:input>0&&cachedKnown?cached/input:null}}
 async function renameCurrent(){if(!current)return;const sid=current.ID;const value=prompt('Session title',current.Title||'');if(value===null||!value.trim())return;try{await Desktop.RenameSession(sid,value.trim());if(current?.ID!==sid)return;current={...current,Title:value.trim()};sessions=sessions.map(s=>s.ID===sid?{...s,Title:value.trim()}:s)}catch(e){if(current?.ID===sid)error=String(e)}}
 function onConversationScroll(e:Event){const el=e.currentTarget as HTMLElement;followScroll=el.scrollHeight-el.scrollTop-el.clientHeight<80}
 function scroll(){if(!followScroll||scrollFrame)return;scrollFrame=requestAnimationFrame(()=>{scrollFrame=0;bottom?.scrollIntoView?.({behavior:'auto',block:'end'})})}
 async function refresh(){try{sessions=await Desktop.Sessions();publishSession();connected=true;if(!current&&sessions.length)await open(sessions[0].ID)}catch(e){error=String(e);connected=false}}
 async function loadConfig(expected?:string){const id=expected||current?.ID;if(!id)return;try{const value=await Desktop.Config();if(current?.ID!==id)return;config=value}catch(e){if(current?.ID===id)error=String(e)}}
 async function changeConfig(kind:'model'|'effort'|'permission',value:string){if(configBusy||!current)return;const sid=current.ID;configBusy=true;try{await Desktop.UpdateSessionConfig(kind==='model'?value:null,kind==='effort'?value:null,kind==='permission'?value:null);if(current?.ID===sid)await loadConfig(sid)}catch(e){if(current?.ID===sid)error=String(e)}finally{configBusy=false}}
 async function runSlash(command:string){paletteOpen=false;input='';const sid=current?.ID;try{await Desktop.RunCommand(command);if(command.trim()==='/clear'){workspace.clearTools();paneOrder=workspace.panes.map(p=>p.id);publishPanes();relayout()}else if(command.trim()==='/new'){await refresh()}}catch(e){if(!sid||current?.ID===sid)error=String(e)}}
 async function open(id:string,opts?:{keepRequest?:boolean}){transcriptContext=false;const request=opts?.keepRequest?historyRequest:++historyRequest;config=null;try{const s=await Desktop.OpenSession(id);if(request!==historyRequest)return;let terminalStopError='';const hasTerminals=terminals.size>0||[...workspace.panes,...workspace.queue].some(p=>p.kind==='personal-terminal');if(workspaceSession!==id&&hasTerminals){terminalStopError=await stopSessionTerminals();if(request!==historyRequest)return}workspaceSession=id;current=s.session;historySession=id;loadingOlder=false;usageStats=null;usageError='';usageSession=s.session.ID;contextUsage=s.snapshot?.ContextUsage||null;sessions=s.sessions?.length?s.sessions:sessions;publishSession();lastSequence=s.snapshot.Sequence||0;restoreWorkspace(s);contextUsage=s.snapshot?.ContextUsage||null;relayout();goal=null;goalDetailsOpen=false;messages=restoredMessages(s.history||[],s.snapshot.Messages||[]);olderOffset=s.history_page?.Offset||0;hasOlder=olderOffset>0;interactions=s.interactions||[];connected=true;activeTurn=s.snapshot.ActiveTurnID||'';busy=!!activeTurn;cancelling=false;completionHandled=false;error=terminalStopError;config=s.snapshot?.Configuration||null;goal=normalizeGoal((s.snapshot as any)?.Goal??(s.snapshot as any)?.goal);if(goal)applyGoalSnapshot(goal);await loadConfig(id);if(request!==historyRequest)return;usageSession=id;usageStats=null;usageError='';loadUsageIfOpen();scroll()}catch(e){if(request===historyRequest){error=String(e);connected=false}}}
 async function create(){rememberDialogReturnFocus();newDir=current?.WorkingDir||'';directoryError='';newSessionOpen=true}
 async function chooseDirectory(){try{const path=await Desktop.PickDirectory();if(path)newDir=path}catch(e){directoryError=String(e)}}
 async function createInDirectory(){try{await Desktop.ValidateDirectory(newDir);const s=await Desktop.NewSession(newDir);recentDirs=[newDir,...recentDirs.filter(x=>x!==newDir)].slice(0,8);try{localStorage.setItem('feather.recentDirs',JSON.stringify(recentDirs))}catch{};newSessionOpen=false;await refresh();await open(s.ID)}catch(e){directoryError=String(e)}}
 async function loadSettings(){settingsError='';if(settingsScope==='project'&&!current){settingsDraft=null;settingsSaved=null;settingsError='Select or create a session to edit project settings. Global settings are available without a session.';return}try{const value=await Desktop.ManagedConfig(settingsScope);const layer=structuredClone(value.layer||{});if(!layer.goal||typeof layer.goal!=='object')layer.goal={judge_model:'',max_rounds:0};else layer.goal={judge_model:String(layer.goal.judge_model||''),max_rounds:Number(layer.goal.max_rounds??0)};settingsDraft=layer;settingsSaved=cloneConfigValue(layer);if(settingsDraft.providers)for(const [name,p] of Object.entries(settingsDraft.providers) as [string,any][])p._name=name;if(settingsDraft.subagents)for(const [name,p] of Object.entries(settingsDraft.subagents) as [string,any][])p._name=name;if(settingsDraft.mcp)for(const [name,p] of Object.entries(settingsDraft.mcp) as [string,any][])p._name=name;discardPending=false}catch(e){settingsError=String(e)}}
 function closeSettings(){if(settingsChanged())showDiscardConfirmation();else settingsOpen=false}
 function confirmDiscard(){discardPending=false;discardReturnFocus=null;if(pendingScope){settingsScope=pendingScope;pendingScope='';settingsDraft=null;settingsSaved=null;void loadSettings().then(()=>tick().then(()=>settingsDialog?.querySelector<HTMLElement>('select[aria-label=\"Configuration scope\"]')?.focus()));return}settingsDraft=cloneConfigValue(settingsSaved);settingsOpen=false}
 function nextDraftName(collection:any,base:string){const used=new Set(Object.values(collection||{}).map((item:any)=>String(item?._name||'')));if(!used.has(base))return base;let suffix=2;while(used.has(`${base} ${suffix}`))suffix++;return `${base} ${suffix}`}
 function addProvider(){settingsError='';const id='provider_'+crypto.randomUUID();const name=nextDraftName(settingsDraft.providers,'New provider');settingsDraft.providers={...(settingsDraft.providers||{}),[id]:{_id:id,_name:name,base_url:'https://api.example.com',api_key_env:'API_KEY'}}}
 function removeProvider(name:string){const next={...settingsDraft.providers};delete next[name];settingsDraft.providers=next}
 function renameObject(obj:any,oldName:string,newName:string,value:any){const next={...obj};delete next[oldName];next[newName]=value;return next}
 function addProfile(){settingsError='';const id='profile_'+crypto.randomUUID();const name=nextDraftName(settingsDraft.subagents,'New profile');settingsDraft.subagents={...(settingsDraft.subagents||{}),[id]:{_id:id,_name:name,provider:'',model:'',effort:'medium',description:'',context_window:0,max_output_tokens:0}};if(!settingsDraft.models?.main||!settingsDraft.subagents[settingsDraft.models.main])settingsDraft.models={...(settingsDraft.models||{}),main:id}}
 function removeProfile(name:string){const profiles={...settingsDraft.subagents};delete profiles[name];settingsDraft.subagents=profiles;for(const [role,target] of Object.entries(settingsDraft.models||{}))if(target===name){if(role==='main'){const replacement=Object.keys(profiles)[0];settingsDraft.models={...settingsDraft.models,main:replacement||''}}else delete settingsDraft.models[role]}}
 function addMcp(){settingsError='';const id='mcp_'+crypto.randomUUID();const name=nextDraftName(settingsDraft.mcp,'New server');settingsDraft.mcp={...(settingsDraft.mcp||{}),[id]:{_id:id,_name:name,description:'',transport:'stdio',command:'',args:[],enabled:true}}}
 function removeMcp(name:string){settingsError='';const next={...settingsDraft.mcp};delete next[name];settingsDraft.mcp=next}
 function setNumber(section:string,key:string,value:string){settingsDraft[section]={...(settingsDraft[section]||{}),[key]:value===''?0:Number(value)}}
 let defaultEffort=$derived(settingsDraft?.subagents?.[settingsDraft?.models?.main]?.effort||'medium');function setDefaultEffort(value:string){const name=settingsDraft.models.main;if(name&&settingsDraft.subagents[name])settingsDraft.subagents[name].effort=value}
 function currentSettingsError(){if(settingsError.startsWith('Configuration JSON is invalid'))return settingsError;if(settingsError&&/mcp integration .* requires a description/i.test(settingsError)){const invalid=Object.values(settingsDraft?.mcp||{}).some((server:any)=>server.enabled!==false&&!String(server.description||'').trim());return invalid?settingsError:''}if(settingsError&&/mcp integration .* requires command/i.test(settingsError)){const invalid=Object.values(settingsDraft?.mcp||{}).some((server:any)=>server.enabled!==false&&server.transport==='stdio'&&!String(server.command||'').trim());return invalid?settingsError:''}return settingsError}
 function validDraft(){if(currentSettingsError())return false;if(!settingsDraft)return false;const mainProfile=String(settingsDraft.models?.main||'');if(!mainProfile||!settingsDraft.subagents?.[mainProfile])return false;const raw=String(settingsDraft.max_panes??'0');if(raw.trim()==='')return false;const max=Number(raw);if(!Number.isInteger(max)||max<0||max>32)return false;const goalRounds=Number(settingsDraft.goal?.max_rounds??0);if(!Number.isInteger(goalRounds)||goalRounds<0)return false;for(const [name,p] of Object.entries(settingsDraft.providers||{}) as [string,any][])if(!(p._name||name).trim()||!/^https?:\/\//.test(p.base_url)||/[=\x00]/.test(p.api_key_env))return false;for(const [name,p] of Object.entries(settingsDraft.subagents||{}) as [string,any][])if(!(p._name||name).trim()||!p.model?.trim()||!p.description?.trim())return false;return true}
 function draftIssues(){const issues:string[]=[];if(!settingsDraft)return issues;const mainProfile=String(settingsDraft.models?.main||'');if(!mainProfile||!settingsDraft.subagents?.[mainProfile])issues.push('Choose a default model profile before saving settings for new sessions.');const max=Number(settingsDraft.max_panes??0);if(!Number.isInteger(max)||max<0||max>32)issues.push('Maximum visible panes must be a whole number from 0 to 32.');const goalRounds=Number(settingsDraft.goal?.max_rounds??0);if(!Number.isInteger(goalRounds)||goalRounds<0)issues.push('Goal maximum judging rounds must be a non-negative whole number.');for(const [name,p] of Object.entries(settingsDraft.providers||{}) as [string,any][])if(!(p._name||name).trim())issues.push('Provider name is required.');else if(!/^https?:\/\//.test(p.base_url||''))issues.push(`Provider ${(p._name||name)} needs an HTTP(S) base URL.`);for(const [name,p] of Object.entries(settingsDraft.subagents||{}) as [string,any][])if(!(p._name||name).trim()||!p.model?.trim()||!p.description?.trim())issues.push(`Profile ${(p._name||name)} needs a name, model, and description.`);return issues}
 function cloneConfigValue(value:any):any{if(Array.isArray(value))return value.map(cloneConfigValue);if(value&&typeof value==='object')return Object.fromEntries(Object.entries(value).filter(([key])=>key!=='_name'&&key!=='_id').map(([key,item])=>[key,cloneConfigValue(item)]));return value}
 function stripPrivate(value:any):any{if(Array.isArray(value))return value.map(stripPrivate);if(value&&typeof value==='object')return Object.fromEntries(Object.entries(value).filter(([key])=>key!=='_name'&&key!=='_id').map(([key,item])=>[key,stripPrivate(item)]));return value}
 function settingsChanged(){return !!settingsDraft&&JSON.stringify(stripPrivate(settingsDraft))!==JSON.stringify(stripPrivate(settingsSaved))}
 async function saveSettings(){if(!settingsDraft||!validDraft())return;try{const patch:any={};for(const key of ['providers','models','subagents','mcp'])if(JSON.stringify(stripPrivate(settingsDraft[key]))!==JSON.stringify(stripPrivate(settingsSaved[key])))patch[key==='mcp'?'MCP':key[0].toUpperCase()+key.slice(1)]=settingsDraft[key];for(const key of ['permissions','rtk','context','budget','web','cache'])if(JSON.stringify(settingsDraft[key])!==JSON.stringify(settingsSaved[key]))patch[key[0].toUpperCase()+key.slice(1)]=settingsDraft[key];if(Number(settingsDraft.max_panes)!==Number(settingsSaved.max_panes))patch.MaxPanes=Number(settingsDraft.max_panes)||0;if(Number(settingsDraft.subagent_concurrency)!==Number(settingsSaved.subagent_concurrency))patch.SubagentConcurrency=Number(settingsDraft.subagent_concurrency)||0;const goalDraft=settingsDraft.goal||{};const goalSaved=settingsSaved.goal||{judge_model:'',max_rounds:0};const goalFields:Record<string,any>={};const goalJudge=String(goalDraft.judge_model??'').trim();const savedGoalJudge=String(goalSaved.judge_model??'').trim();if(goalJudge!==savedGoalJudge)goalFields['goal.judge_model']=goalJudge;const goalRounds=Number(goalDraft.max_rounds??0);const savedGoalRounds=Number(goalSaved.max_rounds??0);if(goalRounds!==savedGoalRounds)goalFields['goal.max_rounds']=goalRounds;if(Object.keys(goalFields).length)patch.Fields={...(patch.Fields||{}),...goalFields};for(const key of ['providers','subagents','mcp'])if(patch[key==='mcp'?'MCP':key[0].toUpperCase()+key.slice(1)]){const collection=patch[key==='mcp'?'MCP':key[0].toUpperCase()+key.slice(1)];for(const [oldName,value] of Object.entries(collection) as [string,any][]){const newName=(value as any)._name||oldName;delete (value as any)._name;if(newName!==oldName){delete collection[oldName];collection[newName]=value}}}await Desktop.UpdateManagedConfig(settingsScope,patch);await loadSettings()}catch(e){settingsError=String(e)}}
 async function send(){
  let text=input.trim();
  if(text.startsWith('/')){await runSlash(text);return}
  if(!text)return;
  if(!current){
   try{
    const created=await Desktop.NewSession('.');
    await open(created.ID);
    text=input.trim();
    if(!text)return;
   }catch(e){error=`Could not start a conversation: ${String(e)}`;return}
  }
  const sid=current?.ID;
  if(!sid){error='Could not open a conversation. Your message is still here, so you can retry.';return}
  if(busy||activeTurn){error='A turn is already in progress. Your message is still here, so retry after it finishes.';return}
  completionHandled=false;cancelling=false;workspace.clearTools();paneOrder=workspace.panes.map(p=>p.id);publishPanes();relayout();busy=true;
  try{await Desktop.Send(text);if(current?.ID===sid)scroll()}
  catch(e){if(current?.ID!==sid)return;error=String(e);if(!activeTurn)busy=false}
  if(current?.ID===sid){input=input||text;}
 }
 async function cancel(){
  if(cancelling)return;
  const sid=current?.ID;
  cancelling=true;
  try{
   await Desktop.Cancel();
   if(current?.ID===sid)notice='Cancelling turn…';
  }catch(e){
   if(current?.ID===sid)error=String(e);
  }finally{
   cancelling=false;
  }
 }
 async function reply(i:Inter,value:string){const sid=current?.ID;try{await Desktop.Respond(i.ID,[value]);if(current?.ID!==sid)return;interactions=interactions.filter(x=>x.ID!==i.ID)}catch(e){if(current?.ID===sid)error=String(e)}}
 async function copyLatestAssistant(){const last=[...messages].reverse().find(m=>m.role==='assistant'&&!!m.content?.trim());if(!last){error='No assistant message to copy';return}if(!navigator.clipboard?.writeText){error='Clipboard is unavailable';return}try{await navigator.clipboard.writeText(last.content||'');error='';notice='Latest assistant message copied'}catch(e){error=String(e)}}

 function updateTodo(state:any){
  const content=JSON.stringify(state||{});
  workspace.setTodo(content,todoItems(content).length>0);
  workspace.panes=[...workspace.panes];publishPanes();
  paneOrder=workspace.panes.map(p=>p.id);
  relayout();
 }
 function restoreWorkspace(s:any){
  const old=workspace;workspace=new Workspace();publishPanes();if(host)workspace.setViewport(host.clientWidth,host.clientHeight);paneOrder=[];
  const todo=JSON.stringify(s.snapshot?.Todo||{});
  workspace.setTodo(todo,todoItems(todo).length>0);
  const now=Date.now();const snap=s.snapshot||{};
  type Restored={id:string;callID:string;name:string;output:string;status:Pane['status'];at:number;subagent:boolean};
  const restored=new Map<string,Restored>();const restoredCalls=new Set<string>();const pending=new Map<string,string>();
  const knownCalls=new Set<string>();
  const keyFor=(turn:string,callID:string)=>JSON.stringify([turn,callID]);
  const atOf=(value:any,fallback:number)=>{const parsed=Number(new Date(value??fallback).getTime());return Number.isFinite(parsed)?parsed:fallback};
  const ensure=(turn:string,callID:string,name:string,subagent:boolean)=>{
   if(!callID)return null;
   if(!subagent&&!toolPaneAllowed(name))return null;
   const id=keyFor(turn,callID);let item=restored.get(id);
   if(!item){item={id,callID,name:name||'Tool',output:'',status:'running',at:now,subagent};restored.set(id,item);restoredCalls.add(callID)}
   else if(name&&(!item.name||item.name==='Tool'))item.name=name;
   return item;
  };
  const settle=(key:string,status:Exclude<Pane['status'],'running'>,output?:string,at?:number)=>{
   const item=restored.get(key);if(!item||item.status!=='running')return;
   item.status=status;if(output)item.output=output;if(at!==undefined&&Number.isFinite(at))item.at=at;
   restoredCalls.add(item.callID);pending.delete(key);
  };
  for(const record of s.history||[]){
   const turn=record.AgentID?`subagent-${record.AgentID}`:(record.TurnID||'');
   const agent=!!record.AgentID||turn.startsWith('subagent-');
   for(const c of record.Calls||[]){
    const callID=c.ID||c.Id;if(!callID)continue;knownCalls.add(callID);
    const key=keyFor(turn,callID);const item=ensure(turn,callID,c.Name||c.name||'Tool',agent);
    if(item&&item.status==='running')pending.set(key,turn);
   }
   const raw=record.ToolResults||[];const rs=raw.length?raw:(record.Type==='tool_result'?[record]:[]);
   for(const result of rs){
    if(!result.ToolCallID)continue;
    if(result.ToolName==='todo'&&!result.AgentID)continue;
    const rturn=result.AgentID?`subagent-${result.AgentID}`:(result.TurnID||record.TurnID||turn);
    const rAgent=!!result.AgentID||rturn.startsWith('subagent-');
    const key=keyFor(rturn,result.ToolCallID);knownCalls.add(result.ToolCallID);
    ensure(rturn,result.ToolCallID,result.ToolName||restored.get(key)?.name||'Tool',rAgent);
    settle(key,result.Error?'failed':'complete',result.Output||result.Error||'',atOf(result.At||record.At,now));
   }
   if(record.Type==='turn_cancelled'||record.Type==='turn_failed'||record.Type==='turn_completed'){
    const at=atOf(record.At,now);
    const status:Exclude<Pane['status'],'running'>=record.Type==='turn_cancelled'?'cancelled':'failed';
    const output=record.Type==='turn_cancelled'?'tool interrupted: turn cancelled':record.Type==='turn_failed'?'tool interrupted: turn failed':'tool interrupted: turn completed without result';
    for(const [key,pturn] of [...pending]){
     if(record.TurnID&&pturn&&pturn!==record.TurnID)continue;
     settle(key,status,output,at);
    }
   }
   if(record.Type==='user_message'){
    const at=atOf(record.At,now);
    for(const [key] of [...pending])settle(key,'failed','tool interrupted: previous turn ended',at);
   }
  }
  const activeTurn=snap.ActiveTurnID||'';
  for(const [key,pturn] of [...pending])if(!activeTurn||pturn!==activeTurn)settle(key,'failed','tool interrupted: previous turn ended',now);
  if(activeTurn){
   for(const m of snap.Messages||[])for(const c of m.ToolCalls||[]){
    const call=c.ID||c.id;const name=c.Name||c.name||'';
    if(!call||name==='todo'||!knownCalls.has(call)||restoredCalls.has(call)||restored.has(keyFor(activeTurn,call)))continue;
    const key=keyFor(activeTurn,call);const item=ensure(activeTurn,call,name,activeTurn.startsWith('subagent-'));
    if(item&&item.status==='running')pending.set(key,activeTurn);
   }
  }
  for(const item of restored.values()){
   const prior=old.findPane(item.id);
   const at=prior?.finishedAt||item.at;
   const finished=item.status!=='running';
   const content=item.output||(item.status==='cancelled'?'tool interrupted: turn cancelled':item.status==='failed'?'Failed':finished?'Completed':'Running…');
   const pane:Pane={id:item.id,kind:toolKind(item.name),title:item.name||'Tool',content,status:item.status,subagent:item.subagent};
   if(finished){pane.finishedAt=at;pane.expiresAt=prior?.expiresAt??now+RETENTION_MS}
   workspace.add(pane);paneOrder.push(item.id);
  }
  workspace.panes=[...workspace.panes];publishPanes();
 }
 onMount(()=>{ensureHighlight().catch(e=>error=String(e));const terminalData=Events.On('desktop:terminal:data',(e:any)=>{for(const [id,x] of terminals){const p=workspace.findPane(id);if(p?.content===e.data?.id)x.term.write(e.data.data||'')}});const terminalExit=Events.On('desktop:terminal:exit',(e:any)=>{for(const [id,x] of terminals){const p=workspace.findPane(id);if(p?.content===e.data?.id){x.term.write('\r\n[process exited]\r\n');}}});terminalEvents=[terminalData,terminalExit];refresh();Desktop.SlashCommands().then(x=>slashCommands=x).catch(e=>error=String(e));const resizeObserver=typeof ResizeObserver!=="undefined"?new ResizeObserver(()=>{relayout();for(const [id,t] of terminals){try{t.fit.fit();const p=workspace.findPane(id);if(p)Desktop.ResizePersonalTerminal(p.content,t.term.cols,t.term.rows).catch(()=>{})}catch{}}}):null;resizeObs=resizeObserver;if(host)resizeObserver?.observe(host);timer=setInterval(()=>{const before=workspace.panes.map(p=>p.id).join('|');workspace.expire();workspace.panes=[...workspace.panes];publishPanes();if(before!==workspace.panes.map(p=>p.id).join('|'))relayout()},1000);const offState=Events.On('desktop:state',(e:any)=>{const s=e.data;if(s.session?.ID&&workspaceSession&&workspaceSession!==s.session.ID)return;if(s.session?.ID&&current?.ID!==s.session.ID){usageStats=null;usageError='';usageSession=s.session.ID;}if(s.session?.ID)workspaceSession=s.session.ID;current=s.session;sessions=s.sessions||sessions;publishSession();config=s.snapshot?.Configuration||null;lastSequence=s.snapshot.Sequence||0;restoreWorkspace(s);contextUsage=s.snapshot?.ContextUsage||null;relayout();messages=restoredMessages(s.history||[],s.snapshot.Messages||[]);olderOffset=s.history_page?.Offset||0;hasOlder=olderOffset>0;interactions=s.interactions||[];connected=true;activeTurn=s.snapshot.ActiveTurnID||'';busy=!!activeTurn;cancelling=false;completionHandled=false;error='';goal=normalizeGoal((s.snapshot as any)?.Goal??(s.snapshot as any)?.goal);if(goal)applyGoalSnapshot(goal);else goalDetailsOpen=false;if(!config)loadConfig();scroll()});const offEvent=Events.On('desktop:event',(e:any)=>{const v=e.data;if(v.SessionID&&current?.ID!==v.SessionID)return;if(v.Sequence&&v.Sequence<=lastSequence)return;if(v.Sequence)lastSequence=v.Sequence;if(v.Goal)applyGoalUpdate(v.Goal);const a=v.Event||{};
 if(['agent.message.delta','agent.tool_calls','tool.started',
     'agent.completed','agent.cancelled','agent.failed'].includes(a.Type)){
  if(a.Type==='agent.completed'||a.Type==='agent.cancelled'||a.Type==='agent.failed'){if(completionHandled)return;completionHandled=true}
  finishReasoning();
 }
if(a.ContextUsage)contextUsage=a.ContextUsage;if(a.Type==='config.changed'){const sid=current?.ID;loadConfig().then(()=>{if(current?.ID!==sid)return})}if(a.Type==='agent.message.delta'){const ix=lastAssistant();if(ix>=0)messages[ix]={...messages[ix],content:(messages[ix].content||'')+a.Text};else messages=[...messages,{role:'assistant',content:a.Text}];scroll()}else if(a.Type==='agent.reasoning.delta'||a.Type==='agent.reasoning.summary'){
 appendReasoning(a.Text);
 }else if(a.Type==='agent.reasoning.block_done'||a.Type==='agent.reasoning.done'){
 finishReasoning(a.ReasoningDuration);
 }else if([
  'tool.started',
  'tool.output.delta',
  'tool.artifact',
  'tool.completed',
  'tool.failed',
  'process.exit_output',
  'process.completed',
  'process.failed'
 ].includes(a.Type)||a.Type==='subagent.event'){
  let callID=a.Call?.id||a.Call?.ID;let name=a.Call?.name||a.Call?.Name||a.ToolName||'Tool';let turn=v.TurnID||'';let event=a;let nestedAgent='';
  if(turn.startsWith('subagent-'))turn=turn.slice('subagent-'.length);
  if(a.Type==='subagent.event'){try{const nested=typeof a.Data==='string'?JSON.parse(a.Data):a.Data||{};event=nested.event||nested.Event||nested;callID=event.Call?.id||event.Call?.ID;name=event.Call?.name||event.Call?.Name||event.ToolName||name;nestedAgent=nested.agent_id||nested.AgentID||nested.AgentId||'';turn=nestedAgent||turn}catch{}}
  if(a.Type==='subagent.event'&&['agent.completed','agent.cancelled','agent.failed'].includes(event.Type)){
   settleSubagentPanes(nestedAgent,event.Type==='agent.cancelled'?'cancelled':'failed');
   return;
  }
  if(!callID)return;
  const id=JSON.stringify([turn,callID]);if(workspace.isRetired(id))return;toolMeta[id]={...(toolMeta[id]||{}),name,args:event.Call?.arguments??toolMeta[id]?.args??'',duration:event.Duration??toolMeta[id]?.duration,cwd:event.WorkingDir||event.Cwd||toolMeta[id]?.cwd||current?.WorkingDir,agent:nestedAgent||toolMeta[id]?.agent,exitStatus:event.ExitCode??event.ExitStatus};
  if(name==='computer_use'){
   if(event.Type==='tool.started'){let action='action';try{const raw=event.Call?.arguments??toolMeta[id]?.args;action=String((typeof raw==='string'?JSON.parse(raw):raw||{}).action||'action')}catch{};computerUseCalls={...computerUseCalls,[id]:{action,sessionID:String(v.SessionID||current?.ID||'')}};computerUseScreenshot=Object.values(computerUseCalls).some(x=>x.action==='screenshot')}
   else if(event.Type==='tool.completed'||event.Type==='tool.failed'){const next={...computerUseCalls};delete next[id];computerUseCalls=next;computerUseScreenshot=Object.values(next).some(x=>x.action==='screenshot')}
  }
  if(name==='todo'&&!nestedAgent&&!String(v.TurnID||'').startsWith('subagent-')){
   const ix=messages.findIndex(m=>m.tool_call_id===id);

   if(event.Type==='tool.started'&&ix<0){
    messages=[...messages,{
     role:'tool',name,content:'Running…',tool_call_id:id
    }];
   }else if(event.Type==='tool.completed'||event.Type==='tool.failed'){
    if(ix<0||messages[ix].content==='Running…'){
     const activity={
      role:'tool',name,
      content:event.Type==='tool.failed'?'Failed':'Completed',
      tool_call_id:id
     };

     if(ix>=0)messages[ix]=activity;
     else messages=[...messages,activity];
    }
   }

   scroll();
   return;
  }
  if(!toolPaneAllowed(name))return;

  if(event.Type==='tool.started'){
   if(!workspace.findPane(id)){
    addTool(id,name,'Running…','running',{subagent:!!nestedAgent});
    if(!messages.some(m=>m.role==='tool'&&m.tool_call_id===id))messages=[...messages,{role:'tool',name,content:'Running…',tool_call_id:id}];
   }
  }else if(event.Type==='tool.artifact'){
   const pane=workspace.findPane(id);
   if(pane&&pane.status==='running'){
    let artifact:any={};
    try{
     artifact=typeof event.Data==='string'?JSON.parse(event.Data):event.Data||{};
    }catch{}
    toolMeta[id]={...(toolMeta[id]||{}),artifact};syncPane(id,{title:artifact.path||pane.title,content:JSON.stringify({raw:artifact.diff||artifact.content||JSON.stringify(artifact,null,2),artifact},null,2)});
   }
  }else if(event.Type==='tool.output.delta'||event.Type==='process.exit_output'){
   const pane=workspace.findPane(id);
   if(pane&&pane.status==='running'){
    const output=event.Output||event.Text||'';
    const previous=pane.content==='Running…'?'':pane.content;
    syncPane(id,{
     content:event.Type==='process.exit_output'?output:previous+output
    });workspace.panes=[...workspace.panes];publishPanes();rects=layoutRects(workspace.root,layoutWidth,layoutHeight);
   }
  }else if(event.Type==='tool.completed'||event.Type==='tool.failed'||event.Type==='process.completed'||event.Type==='process.failed'){
   if(!workspace.findPane(id))addTool(id,name,'','running',{subagent:!!nestedAgent});

   const pane=workspace.findPane(id);
   const failed=event.Type==='tool.failed'||event.Type==='process.failed';toolMeta[id]={...(toolMeta[id]||{}),duration:event.Duration,cwd:current?.WorkingDir,exitStatus:event.ExitCode??event.ExitStatus};
   const output=event.Output||(failed?
    (typeof event.Err==='string'?event.Err:event.Err?.message||'Tool failed'):'');

   if(pane&&pane.status==='running'){
    const hasTerminalOutput=pane.kind==='terminal'&&
     !!pane.content&&pane.content!=='Running…';

    syncPane(id,{
     content:hasTerminalOutput&&!failed?pane.content:
      output||(pane.content==='Running…'?'':pane.content)
    });

    workspace.finish(id,failed);
    workspace.panes=[...workspace.panes];publishPanes();
    relayout();
   }

   const label=failed?'Failed':'Completed';
   const ix=messages.findIndex(m=>m.tool_call_id===id);
   if(ix>=0){
    if(messages[ix].content==='Running…')messages[ix]={...messages[ix],content:label};
   }else{
    messages=[...messages,{
     role:'tool',name,content:label,tool_call_id:id
    }];
   }
  }

  scroll();
 }else if(a.Type==='todo.updated'){updateTodo(a.Data||a.Text||{})}else if(a.Type==='interaction.requested'||a.Type==='clarification.requested'||a.Type==='permission.requested'){const sid=current?.ID;Desktop.PendingInteractions().then((x:any)=>{if(current?.ID===sid)interactions=x}).catch(()=>{})}else if(['agent.completed','agent.cancelled','agent.failed'].includes(a.Type)){computerUseCalls={};computerUseScreenshot=false;const status:Exclude<Pane['status'],'running'>=a.Type==='agent.cancelled'?'cancelled':'failed';settleRunningPanes(status);settleToolMessages(status);busy=false;activeTurn='';cancelling=false;loadUsageIfOpen();reloadHistory()}});const offTurnDone=Events.On('desktop:turn_done',(e:any)=>{const sid=e.data?.SessionID;if(sid&&current?.ID!==sid)return;if(completionHandled)return;completionHandled=true;computerUseCalls={};computerUseScreenshot=false;const outcome=String(e.data?.Outcome||'').toLowerCase();const status:Exclude<Pane['status'],'running'>=e.data?.Cancelled===true||outcome==='cancelled'?'cancelled':'failed';settleRunningPanes(status);settleToolMessages(status);busy=false;activeTurn='';cancelling=false;loadUsageIfOpen();reloadHistory()});const offConn=Events.On('desktop:connection',(e:any)=>connected=!!e.data?.connected);const offCommand=Events.On('desktop:command',(e:any)=>{const c=e.data?.command;if(c==='clear'){workspace.clearTools();paneOrder=workspace.panes.map(p=>p.id);publishPanes();relayout()}else if(c==='copy'){copyLatestAssistant()}else if(c==='usage'){loadUsage()}else if(c==='settings'){settingsOpen=true;loadSettings()}else if(c==='model'){(document.querySelector('select[aria-label="Model"]') as HTMLSelectElement|null)?.focus()}else if(c==='new'&&e.data?.session){open(e.data.session)}});const offGoal=Events.On('desktop:goal',(e:any)=>{const d=e.data;let sid='';let raw=d;if(d&&typeof d==='object'&&'goal' in d&&'session' in d){sid=String(d.session||'');raw=d.goal;}else if(d&&typeof d==='object'&&'Goal' in d&&'Session' in d){sid=String(d.Session||'');raw=d.Goal;}if(sid&&current?.ID!==sid)return;if(!raw){goal=null;goalDetailsOpen=false;messages=[...messages];return;}applyGoalSnapshot(raw)});const offErr=Events.On('desktop:error',(e:any)=>error=String(e.data));const offInteractions=Events.On('desktop:interactions',(e:any)=>interactions=e.data||[]);return()=>{for(const off of terminalEvents)off();for(const [id,x] of terminals){x.offData();x.term.dispose();const p=workspace.findPane(id);if(p)Desktop.StopPersonalTerminal(p.content).catch(()=>{})}terminals.clear();offState();offEvent();offGoal();offCommand();offTurnDone();offConn();offErr();offInteractions();resizeObserver?.disconnect();resizeObs=null;clearInterval(timer);Desktop.Close()}});


 function pickGoalField(obj:any,...keys:string[]){if(!obj)return undefined;for(const key of keys){if(obj[key]!==undefined&&obj[key]!==null)return obj[key]}return undefined}
 function normalizeGoalVerdict(v:any){if(!v)return null;return {completed:!!pickGoalField(v,'completed','Completed'),feedback:String(pickGoalField(v,'feedback','Feedback')??'')}}
 function normalizeJudgeRecord(r:any){return {round:Number(pickGoalField(r,'round','Round')??0),report:String(pickGoalField(r,'report','Report')??''),model:String(pickGoalField(r,'model','Model')??''),at:String(pickGoalField(r,'at','At')??''),input_tokens:Number(pickGoalField(r,'input_tokens','InputTokens')??0),output_tokens:Number(pickGoalField(r,'output_tokens','OutputTokens')??0),cached_tokens:Number(pickGoalField(r,'cached_tokens','CachedTokens')??0),calls:Number(pickGoalField(r,'calls','Calls')??0),cost_usd:Number(pickGoalField(r,'cost_usd','CostUSD')??0),cost_known:pickGoalField(r,'cost_known','CostKnown')===true,error:String(pickGoalField(r,'error','Error')??''),verdict:normalizeGoalVerdict(pickGoalField(r,'verdict','Verdict')),accepted:pickGoalField(r,'accepted','Accepted')===true}}
 function normalizeGoal(raw:any){if(!raw)return null;return {id:String(pickGoalField(raw,'id','ID')??''),objective:String(pickGoalField(raw,'objective','Objective')??''),effective_objective:String(pickGoalField(raw,'effective_objective','EffectiveObjective')??''),amendments:(pickGoalField(raw,'amendments','Amendments')||[]).map((a:any)=>({text:String(pickGoalField(a,'text','Text')??''),at:String(pickGoalField(a,'at','At')??'')})),status:String(pickGoalField(raw,'status','Status')??''),judge_model:String(pickGoalField(raw,'judge_model','JudgeModel')??''),rounds:Number(pickGoalField(raw,'rounds','Rounds')??0),max_rounds:Number(pickGoalField(raw,'max_rounds','MaxRounds')??0),started_at:String(pickGoalField(raw,'started_at','StartedAt')??''),updated_at:String(pickGoalField(raw,'updated_at','UpdatedAt')??''),completed_at:pickGoalField(raw,'completed_at','CompletedAt')??null,elapsed_seconds:Number(pickGoalField(raw,'elapsed_seconds','ElapsedSeconds')??0),last_report:String(pickGoalField(raw,'last_report','LastReport')??''),feedback:String(pickGoalField(raw,'feedback','Feedback')??''),judging:(pickGoalField(raw,'judging','Judging')||[]).map(normalizeJudgeRecord),judging_cost_usd:Number(pickGoalField(raw,'judging_cost_usd','JudgingCostUSD')??0),judging_cost_known:pickGoalField(raw,'judging_cost_known','JudgingCostKnown')===true,judging_tokens:Number(pickGoalField(raw,'judging_tokens','JudgingTokens')??0),judging_calls:Number(pickGoalField(raw,'judging_calls','JudgingCalls')??0),paused_reason:String(pickGoalField(raw,'paused_reason','PausedReason')??''),notice:String(pickGoalField(raw,'notice','Notice')??'')}}
 function goalLimitLabel(limit:number){return Number(limit)>0?String(Number(limit)):'∞'}
 function goalElapsedLabel(seconds:number){const total=Math.max(0,Math.floor(Number(seconds)||0));const minutes=Math.floor(total/60);const secs=total%60;return minutes>0?`${minutes}m ${secs}s`:`${secs}s`}
 function goalCostLabel(g:any){return g?.judging_cost_known?`$${Number(g.judging_cost_usd||0).toFixed(4)}`:'unknown'}
 function goalSummary(g:any){return `Goal ${g.status} · Round ${g.rounds}/${goalLimitLabel(g.max_rounds)} · ${goalElapsedLabel(g.elapsed_seconds)} · Judge cost ${goalCostLabel(g)}`}
 function judgeRecordLabel(record:any){if(record.error)return 'Error';if(record.verdict)return record.verdict.completed?'Accepted':'Rejected';if(record.accepted)return 'Accepted';return 'Unavailable'}
 function goalAttemptKeyFor(goalId:string,round:number,report:string){return goalId?`goal:${goalId}:${round}:${report}`:`legacy:${round}:${report}`}
 function goalAttemptKeyIn(list:Msg[],goalId:string,round:number,report:string){const exact=goalAttemptKeyFor(goalId,round,report);if(list.some(m=>m.goalKey===exact||m.goalKey===exact+':verdict'))return exact;if(goalId){const legacy=goalAttemptKeyFor('',round,report);if(list.some(m=>m.goalKey===legacy||m.goalKey===legacy+':verdict'))return legacy}return exact}
 function upsertGoalReport(list:Msg[],key:string,report:string){if(!report)return;const existing=list.find(m=>m.role==='assistant'&&m.goalKey===key);if(existing){if(existing.content!==report)existing.content=report;return}for(let i=list.length-1;i>=0;i--){const m=list[i];if(m.role==='user')break;if(m.role==='assistant'&&!m.goalReport&&m.content===report){m.goalKey=key;m.goalReport=true;return}}list.push({role:'assistant',content:report,goalKey:key,goalReport:true})}
 function upsertGoalVerdict(list:Msg[],key:string,round:number,report:string,verdict:any,error:string,accepted:boolean,pending:boolean){const v=normalizeGoalVerdict(verdict)||(!error&&accepted?{completed:true,feedback:''}:null);const payload={round,report,completed:!!v?.completed,accepted:v?!!v.completed:accepted,feedback:v?.feedback||'',error:error||'',pending:!v&&!error&&pending};const existing=list.find(m=>m.role==='goal_verdict'&&m.goalKey===key+':verdict');if(existing){existing.goalVerdict={...existing.goalVerdict,...payload};return}if(!v&&!error&&!pending)return;list.push({role:'goal_verdict',goalKey:key+':verdict',content:'',goalVerdict:payload})}
 function upsertGoalAttempt(list:Msg[],goalId:string,round:number,report:string,verdict:any,error:string,accepted:boolean,pending:boolean){if(round<=0)return;const key=goalAttemptKeyIn(list,goalId,round,report);upsertGoalReport(list,key,report);if(verdict||error||accepted||pending)upsertGoalVerdict(list,key,round,report,verdict,error,accepted,pending)}
 function parseGoalRecord(content:any){let p:any;try{p=JSON.parse(String(content||''))}catch{return null}const round=Number(pickGoalField(p,'round','Round')??0);if(round<=0)return null;return {goalId:String(pickGoalField(p,'goal_id','GoalID')??''),round,report:String(pickGoalField(p,'report','Report')??''),verdict:pickGoalField(p,'verdict','Verdict')??null,error:String(pickGoalField(p,'error','Error')??''),accepted:pickGoalField(p,'accepted','Accepted')===true}}
 function applyGoalSnapshot(raw:any){const g=normalizeGoal(raw);goal=g;if(!g){goalDetailsOpen=false;return}for(const record of g.judging||[])upsertGoalAttempt(messages,g.id,record.round,record.report,record.verdict,record.error,record.accepted,false);if(g.status==='judging'&&g.rounds>0&&g.last_report)upsertGoalAttempt(messages,g.id,g.rounds,g.last_report,null,'',false,true);messages=[...messages]}
 function applyGoalUpdate(raw:any){const update=raw||{};const action=String(pickGoalField(update,'action','Action')??'');const g=normalizeGoal(pickGoalField(update,'goal','Goal'));if(g)goal=g;const round=Number(pickGoalField(update,'round','Round')??0);const report=String(pickGoalField(update,'report','Report')??'');const verdict=pickGoalField(update,'verdict','Verdict')??null;const err=String(pickGoalField(update,'error','Error')??'');if(round>0){const goalId=g?.id||goal?.id||'';upsertGoalAttempt(messages,goalId,round,report||g?.last_report||'','verdict' in update||'Verdict' in update?verdict:null,err,false,action==='judging'&&!verdict&&!err);messages=[...messages]}}
 function verdictLabel(m:Msg){const v=m.goalVerdict;if(!v)return 'Judge verdict';const state=v.error?'Error':v.pending?'Judging…':v.completed?'Accepted':'Rejected';return `Judge verdict · Round ${v.round} · ${state}`}
 function verdictBody(m:Msg){const v=m.goalVerdict;if(!v)return '';const lines:string[]=[];if(v.error)lines.push(`Error: ${v.error}`);else if(v.pending)lines.push('Awaiting judge verdict…');else lines.push(`Outcome: ${v.completed?'Accepted':'Rejected'}`);if(v.feedback)lines.push(`Feedback: ${v.feedback}`);return lines.join('\n')}
 function verdictExpanded(m:Msg){return m.manualExpanded??false}
 function toggleVerdict(m:Msg){m.manualExpanded=!verdictExpanded(m);messages=[...messages]}
 function historyMessages(history:any[]):Msg[]{
  const result:Msg[]=[];
  let assistant:Msg|undefined;
  let roundHasDelta=false;

  for(const r of history){
   if(['system','developer'].includes(String(r.Role||r.role||'').toLowerCase())||['system','runtime_instruction','internal_instruction','runtime.instructions','instruction'].includes(String(r.Type||''))||r.Internal===true||r.RuntimeInstruction===true)continue;
   if(r.Type==='user_message'){
    assistant=undefined;
    roundHasDelta=false;
    result.push({role:'user',content:r.Content});
   }else if(r.Type==='goal_verdict'){
    const parsed=parseGoalRecord(r.Content);
    if(parsed)upsertGoalAttempt(result,parsed.goalId,parsed.round,parsed.report,parsed.verdict,parsed.error,parsed.accepted,false);
    assistant=undefined;
    roundHasDelta=false;
   }else if(r.Type==='assistant_delta'){
    if(!assistant){
     assistant={role:'assistant',content:''};
     result.push(assistant);
    }
    assistant.content=(assistant.content||'')+(r.Content||'');
    roundHasDelta=true;
   }else if(r.Type==='reasoning_block'){
    result.push({
     role:'reasoning',
     content:r.Content,
     streaming:false,
     duration:typeof r.Duration==='number'?r.Duration/1e9:undefined
    });
   }else if(r.Type==='tool_result'){
    const callID=r.ToolCallID||r.Calls?.[0]?.ID||r.Calls?.[0]?.id;
    if(!callID)continue;
    const id=JSON.stringify([
     r.AgentID?'subagent-'+r.AgentID:(r.TurnID||''),
     callID
    ]);
    const prior=result.find(m=>m.role==='tool'&&m.tool_call_id===id);
    const status=r.Error?'Failed':'Completed';
    if(prior)prior.content=status;
    else result.push({
     role:'tool',name:r.ToolName,
     content:status,tool_call_id:id
    });
   }else if(r.Type==='tool_calls'||r.Type==='assistant'){
    const calls=r.Calls||[];
    if(!assistant){
     assistant={role:'assistant',content:''};
     result.push(assistant);
    }
    if(!roundHasDelta&&r.Content){
     assistant.content=(assistant.content||'')+r.Content;
    }
    if(calls.length){
     assistant.tool_calls=[...(assistant.tool_calls||[]),...calls];
    }
    roundHasDelta=false;
   }else if(['turn_completed','turn_failed','turn_cancelled'].includes(r.Type)){
    assistant=undefined;
    roundHasDelta=false;
   }
  }
  return result;
 }

 function historyCovers(history:Msg[],live:Msg[]):boolean{
  if(!history.length)return false;
  const savedUsers=history.filter(m=>m.role==='user');
  const liveUsers=live.filter(m=>m.role==='user');
  if(savedUsers.length<liveUsers.length)return false;
  const offset=savedUsers.length-liveUsers.length;
  if(!liveUsers.every((m,i)=>m.content===savedUsers[offset+i].content))return false;

  const savedLast=history.slice(history.findLastIndex(m=>m.role==='user')+1);
  const liveLast=live.slice(live.findLastIndex(m=>m.role==='user')+1);
  if(liveLast.some(m=>m.role==='assistant'&&m.content)&&
     !savedLast.some(m=>m.role==='assistant'&&m.content))return false;

  return true;
 }

 function restoredMessages(history:any[], snapshot:any[]):Msg[]{
  const persisted=historyMessages(history||[]);
  const snap=(snapshot||[]).map((m:any)=>({role:m.Role,content:m.Role==='tool'?'Finished':m.Content,tool_calls:m.ToolCalls,name:m.Name,tool_call_id:m.ToolCallID} as Msg));
  if(!persisted.length)return snap;
  if(!snap.length)return persisted;
  // Merge persisted assistant fragments into matching snapshot turn without losing snapshot-only user/tool records.
  const mergedSnapshot=[...snap];
  for(const item of persisted){if(item.role==='assistant'&&item.content){const i=mergedSnapshot.findIndex(m=>m.role==='assistant');if(i>=0)mergedSnapshot[i]={...mergedSnapshot[i],content:item.content,tool_calls:item.tool_calls||mergedSnapshot[i].tool_calls};}}
  snap.splice(0,snap.length,...mergedSnapshot);
  // Snapshot is the reliable source for conversational turns; history supplements
  // reasoning and tool activity that snapshots omit, inserted near their turn.
  const output:Msg[]=[];let si=0;
  for(const item of persisted){
   if(item.role==='reasoning'||item.role==='tool'){
    output.push(item);continue;
   }
   const match=snap.findIndex((m,j)=>j>=si&&m.role===item.role&&m.content===item.content);
   if(match>=si){if(item.role==='assistant'&&item.goalReport){snap[match]={...snap[match],content:item.content,goalKey:item.goalKey,goalReport:true};output.push(...snap.slice(si,match+1))}else output.push(...snap.slice(si,match+1));si=match+1}
   else if(item.role==='assistant'&&item.content&&snap.some(m=>m.role==='assistant'&&m.content===item.content))continue;
   else output.push(item);
  }
  output.push(...snap.slice(si));
  return output;
 }

 async function loadOlderMessages(){
  const id=current?.ID;if(!id||loadingOlder||!hasOlder)return;loadingOlder=true;const request=historyRequest;const end=olderOffset;const offset=Math.max(0,end-500);const limit=Math.min(end,500);const el=host?.querySelector('.chat-pane .pane-content') as HTMLElement|null;const priorHeight=el?.scrollHeight||0;const priorTop=el?.scrollTop||0;
  try{const page=await Desktop.LoadHistoryPageBefore(end,limit);if(request!==historyRequest||current?.ID!==id||historySession!==id)return;const older=historyMessages(page?.Records||[]);const live=messages;const keys=new Set(live.map(messageKey));const seen=new Set<string>();const unique=older.filter(m=>{const k=messageKey(m);if(keys.has(k)||seen.has(k))return false;seen.add(k);return true});messages=[...unique,...live];olderOffset=page?.Offset??offset;hasOlder=olderOffset>0;await tick();if(el)el.scrollTop=priorTop+(el.scrollHeight-priorHeight)}catch(e){if(request===historyRequest&&current?.ID===id)error=String(e)}finally{if(request===historyRequest&&current?.ID===id)loadingOlder=false}
 }
 function messageKey(m:Msg){if(m.role==='tool')return `tool:${m.tool_call_id||''}`;if(m.role==='goal_verdict')return `goal_verdict:${m.goalKey||''}`;if(m.role==='assistant'&&m.goalReport)return `assistant:${m.goalKey||''}:${m.content||''}`;return `${m.role}:${m.content||''}:${(m.tool_calls||[]).map(c=>c.id).join(',')}`}
 async function reloadHistory(){
  const id=current?.ID;const request=historyRequest;const sequence=lastSequence;const turn=activeTurn;const priorMessages=[...messages];const priorOffset=olderOffset;
  try{
   // Reload the newest tail as a bounded page. When the user already paged
   // older messages into view, re-fetch the same span so nothing they scrolled
   // up to disappears; otherwise just refresh the tail.
   const page=priorOffset>0?await Desktop.LoadHistoryPage(priorOffset,Math.max(500,1)):await Desktop.NewestHistoryPage(500);
   if(current?.ID!==id||request!==historyRequest||sequence!==lastSequence||turn!==activeTurn)return;
   const previous=priorMessages.filter(m=>m.role==='reasoning'||m.role==='goal_verdict');
   const restored=historyMessages(page?.Records||[]);
   const loadedOlder=priorOffset>0?priorMessages.filter(m=>!historyCovers(restored,priorMessages)):[];
   if(!loadedOlder.length){olderOffset=page?.Offset||0;hasOlder=olderOffset>0}
   const restoredTools=restored.filter(m=>m.role==='tool');
   const merged=historyCovers(restored,priorMessages)?restored:priorMessages;
   for(const tool of restoredTools)if(!merged.some(m=>m.role==='tool'&&m.tool_call_id===tool.tool_call_id))merged.push(tool);
   let index=0;
   for(const m of merged){
    if(m.role!=='reasoning'&&m.role!=='goal_verdict')continue;
    const prior=previous[index++];
    if(prior&&(m.role==='reasoning'?prior.content===m.content:prior.goalKey===m.goalKey||prior.goalKey===undefined)){
     m.manualExpanded=prior?.manualExpanded;
    }
   }
   messages=loadedOlder.length?[...loadedOlder,...merged.filter(m=>!loadedOlder.some(x=>messageKey(x)===messageKey(m)))]:merged;
   scroll();
  }catch{}
 }

 type TodoItem={
  id:string;
  content:string;
  status:'pending'|'in_progress'|'completed'|'cancelled';
 };

 function todoItems(content:string):TodoItem[]{
  try{
   let state=JSON.parse(content);
   if(typeof state==='string')state=JSON.parse(state);
   const items:any[]=Array.isArray(state?.items)?state.items:Array.isArray(state)?state:[];
   return items.map((item,i)=>{
    const raw=typeof item==='string'?{content:item}:item||{};
    const status=String(raw.status||'pending').replace(/_/g,'-');
    const normalized=status==='done'?'completed':status==='in-progress'?'in_progress':status==='cancelled'?'cancelled':status==='completed'?'completed':'pending';
    return {
     id:String(raw.id??i),
     content:String(raw.content??raw.text??raw.title??''),
     status:normalized
    } as TodoItem;
   });
  }catch{return []}
 }

 function todoSymbol(status:string){
  return ({
   pending:'○',
   in_progress:'◉',
   completed:'✓',
   cancelled:'×'
  } as Record<string,string>)[status]||'○';
 }

 function appendReasoning(text:string){
  if(!text)return;
  const last=messages[messages.length-1];

  if(last?.role==='reasoning'&&last.streaming){
   last.content=(last.content||'')+text;
   messages=[...messages];
  }else{
   messages=[...messages,{
    role:'reasoning',
    content:text,
    streaming:true,
    startedAt:Date.now()
   }];
  }
  scroll();
 }

 function finishReasoning(duration?:number){
  const last=[...messages].reverse().find(m=>m.role==='reasoning');
  if(last?.role!=='reasoning'||!last.streaming)return;

  last.streaming=false;
  last.duration=typeof duration==='number'
   ?Math.max(0,duration/1e9)
   :Math.max(0,(Date.now()-(last.startedAt||Date.now()))/1000);

  messages=[...messages];
 }

 function reasoningLabel(m:Msg){
  if(m.streaming)return 'Thinking…';
  return typeof m.duration==='number'
   ?`Thought for ${m.duration.toFixed(1)}s`
   :'Thought';
 }

 function reasoningExpanded(m:Msg){
  return m.manualExpanded??!!m.streaming;
 }

 function toggleReasoning(m:Msg){
  m.manualExpanded=!reasoningExpanded(m);
  messages=[...messages];
 }
 function lastAssistant(){
  const i=messages.length-1;
  return messages[i]?.role==='assistant'?i:-1;
 }
 function suggestions(){const q=(input||slashValue).toLowerCase();return slashCommands.filter(c=>q.startsWith('/')&&!q.includes(' ')&&c.name.startsWith(q))}
 function onComposerInput(event:Event){input=(event.currentTarget as HTMLTextAreaElement).value;slashValue=input;paletteIndex=0;paletteOpen=input.startsWith('/')&&suggestions().length>0}
 function keydown(e:KeyboardEvent){slashValue=(e.currentTarget as HTMLTextAreaElement).value;const list=suggestions();paletteOpen=slashValue.startsWith('/')&&list.length>0;if(e.key==='Escape'&&(paletteOpen||slashValue.startsWith('/'))){paletteOpen=false;input='';slashValue='';e.preventDefault();return}if(e.key==='ArrowDown'&&paletteOpen&&list.length){paletteIndex=(paletteIndex+1)%list.length;e.preventDefault();e.stopPropagation();return}if(e.key==='ArrowUp'&&paletteOpen&&list.length){paletteIndex=(paletteIndex+list.length-1)%list.length;e.preventDefault();e.stopPropagation();return}if(e.key==='Tab'&&paletteOpen&&list.length){e.preventDefault();e.stopPropagation();input=list[paletteIndex].name+' ';slashValue=input;paletteOpen=false;return}if(e.key==='Enter'&&!e.shiftKey){e.preventDefault();e.stopPropagation();if(paletteOpen&&list.length){runSlash(list[paletteIndex].name);return}send()}}
 // Cleanup: stop in-flight transcript searches and pending debouncers when the
 // component is destroyed so no stale result can overwrite the UI later.
 onDestroy(()=>{if(transcriptDebounceTimer){clearTimeout(transcriptDebounceTimer);transcriptDebounceTimer=null}transcriptStaleId++;cancelTranscriptSearch()});
</script>
<svelte:head><title>FeatherAgent</title><meta name="description" content="FeatherAgent coding assistant" /></svelte:head>
<div class="shell" inert={settingsOpen||newSessionOpen} aria-hidden={settingsOpen||newSessionOpen?'true':undefined}>
 <aside class="sidebar"><button class="new-session" onclick={create}><span>＋</span> New session <kbd>⌘ N</kbd></button><div class="section-label">SESSIONS <button aria-label="Refresh sessions" onclick={refresh}>↻</button></div><input class="session-search" aria-label="Search sessions and transcripts" placeholder="Search sessions or type to search transcripts…" bind:value={sessionQuery} oninput={(e)=>{debounceTranscriptSearch((e.target as HTMLInputElement).value)}}/><div class="session-list">{#each visibleSessions() as s}<button class:chosen={current?.ID===s.ID} class="session" onclick={()=>open(s.ID)}><span class="session-dot"></span><span class="session-copy"><span class="session-title">{sessionLabel(s)}</span><small>{s.WorkingDir} · {new Date(s.CreatedAt).toLocaleDateString()}</small></span></button>{/each}{#if transcriptLoading}<p class="transcript-loading">Searching transcripts…</p>{/if}{#if transcriptError}<p class="transcript-error" role="alert">{transcriptError}</p>{/if}{#if transcriptResults.length>0}<details open><summary class="transcript-summary">Transcript matches ({transcriptResults.length})</summary>{#each transcriptResults as r}<button class="transcript-match" onclick={()=>navigateToMatch(r)} title={r.snippet}><span class="match-session">{sessions.find(s=>s.ID===r.sessionID)?.Title||r.sessionID.slice(0,8)}</span><span class="match-type">{r.type}</span><span class="match-snippet">{r.snippet}</span></button>{/each}</details>{/if}{#if sessions.length===0&&!transcriptResults.length}<p class="empty-side">Your sessions appear here.</p>{#if !sessionQuery.trim()}<p class="first-run-guidance">Set up a provider and model before starting your first session.</p><button class="first-run-settings" onclick={()=>openSettings('global')}>Configure provider and model</button>{/if}{/if}</div><div class="sidebar-bottom"><button class="icon-button" aria-label="Settings" onclick={()=>openSettings()}>⚙ Settings</button><span class:online={connected} class="connection-dot" title={connected?'Gateway connected':'Reconnecting…'}></span><span class="connection-label">{connected?'Gateway connected':'Reconnecting…'}</span><button class="icon-button" title="Refresh" aria-label="Refresh gateway connection" onclick={refresh}>↻</button></div></aside>
 <main class="workspace" tabindex="-1" class:computer-use-active={Object.keys(computerUseCalls).length>0&&!computerUseScreenshot}><header class="topbar"><div class="breadcrumbs"><span class="crumb">Workspace</span><span class="slash">/</span><strong>{current?sessionLabel(current):'New conversation'}</strong>{#if current}<button class="session-rename" aria-label="Rename session" title="Rename session" onclick={renameCurrent}>✎</button>{/if}</div><div class="top-status"><span class:online={connected} class="status-led" title={connected?'Connected':'Reconnecting'}></span><span>{connected?'Connected to local gateway':'Connection recovering'}</span><span class="divider"></span><span class="workspace-location">{current?.WorkingDir||'No session'}</span>{#if goal}<button class="goal-status-button" aria-label="Goal status" aria-expanded={goalDetailsOpen} title={goalSummary(goal)} onclick={()=>goalDetailsOpen=!goalDetailsOpen}><span class="goal-dot"></span><strong>Goal {goal.status}</strong><span>Round {goal.rounds}/{goalLimitLabel(goal.max_rounds)}</span><span>{goalElapsedLabel(goal.elapsed_seconds)}</span><span>Judge cost {goalCostLabel(goal)}</span></button>{/if}{#if Object.keys(computerUseCalls).length}<div class="computer-use-indicator" role="status" aria-live="polite"><span class="computer-use-dot" class:capturing={computerUseScreenshot} class:clicking={Object.values(computerUseCalls).some(x=>x.action==='click')}></span><span>Computer Use active</span><button aria-label="Emergency stop Computer Use" title="Emergency stop Computer Use" disabled={computerUseStopping} onclick={emergencyStopComputerUse}>Stop</button></div>{/if}<button class="usage-open" onclick={()=>{usageOpen=true;loadUsage()}}>Usage</button></div></header>{#if usageOpen}<section class="usage-panel" aria-label="Usage statistics"><header><div><strong>Usage</strong><small>{current?.Title||current?.ID||'No session'}</small></div><button aria-label="Close usage" onclick={()=>usageOpen=false}>×</button></header>{#if usageLoading}<p>Loading usage…</p>{:else if usageError}<p role="alert">Usage unavailable: {usageError}</p>{:else if usageStats}{@const total=usageTotals()}<div class="usage-grid"><div><small>Input tokens</small><strong>{formatTokens(total.input)}</strong></div><div><small>Output tokens</small><strong>{formatTokens(total.output)}</strong></div><div><small>Cached input (read)</small><strong>{total.cachedKnown?formatTokens(total.cached):'—'}</strong></div><div><small>Uncached input</small><strong>{formatTokens(total.uncached)}</strong></div><div><small>Cache write tokens</small><strong>{total.cacheCreationKnown?formatTokens(total.cacheCreation):'—'}</strong></div><div><small>Cache hit rate</small><strong>{total.hit!==null?`${(total.hit*100).toFixed(1)}%`:'—'}</strong></div><div><small>Reasoning tokens</small><strong>{total.reasoningKnown?formatTokens(total.reasoning):'—'}</strong></div>{#if total.cost!==null}<div><small>Estimated cost (local)</small><strong>${total.cost.toFixed(4)}</strong></div>{/if}{#if total.providerCost!==null}<div><small>Provider-reported cost</small><strong>${total.providerCost.toFixed(4)}</strong></div>{/if}{#if total.cacheSavings!==null}<div><small>Est. cache savings (counterfactual)</small><strong>${total.cacheSavings.toFixed(4)}</strong></div>{/if}{#if total.cachePreserve!==null}<div><small>Est. preserve cost</small><strong>${total.cachePreserve.toFixed(4)}</strong></div>{/if}{#if total.cacheRebuild!==null}<div><small>Est. rebuild cost</small><strong>${total.cacheRebuild.toFixed(4)}</strong></div>{/if}{#if total.confidence!==null}<div><small>Cache decision confidence</small><strong>{(total.confidence*100).toFixed(0)}%</strong></div>{/if}{#if total.keepaliveCalls>0}<div><small>Keepalive calls</small><strong>{total.keepaliveCalls}</strong></div><div><small>Est. net keepalive savings</small><strong>${total.keepaliveNet.toFixed(4)}</strong></div>{/if}{#if total.rtk}<div><small>RTK saved</small><strong>{formatTokens(total.rtk)}</strong></div>{/if}</div><p class="usage-note">Cache savings are local counterfactual estimates based on observed tokens; they are not provider-reported realized savings.</p>{:else}<p>No usage recorded for this session.</p>{/if}</section>{/if}{#if goal&&goalDetailsOpen}<section class="usage-panel goal-panel" aria-label="Goal details"><header><div><strong>Goal</strong><small>{goalSummary(goal)}</small></div><button aria-label="Close goal details" onclick={()=>goalDetailsOpen=false}>×</button></header><dl class="goal-details"><dt>Lifecycle state</dt><dd>{goal.status}</dd><dt>Original objective</dt><dd>{goal.objective||'—'}</dd><dt>Effective objective</dt><dd>{goal.effective_objective||'—'}</dd>{#if goal.judge_model}<dt>Judge model</dt><dd>{goal.judge_model}</dd>{/if}<dt>Judging cost</dt><dd>{goalCostLabel(goal)}{#if goal.judging_cost_known} · {goal.judging_calls} calls · {formatTokens(goal.judging_tokens)} tokens{/if}</dd></dl>{#if goal.amendments?.length}<h4>Steering amendments</h4><ol class="goal-amendments">{#each goal.amendments as amendment}<li>{amendment.text}</li>{/each}</ol>{:else}<h4>Steering amendments</h4><p class="goal-empty">None.</p>{/if}<h4>Judging history</h4>{#if goal.judging?.length}<ol class="goal-judging">{#each goal.judging as record}<li><strong>Round {record.round} · {judgeRecordLabel(record)}</strong>{#if record.verdict?.feedback}<span>{record.verdict.feedback}</span>{/if}{#if record.error}<span>{record.error}</span>{/if}<small>{record.model?`${record.model} · `:''}{record.cost_known?`$${Number(record.cost_usd||0).toFixed(4)}`:'cost unknown'}</small></li>{/each}</ol>{:else}<p class="goal-empty">No judging rounds yet.</p>{/if}{#if goal.paused_reason}<p class="goal-notice">Paused: {goal.paused_reason}</p>{/if}{#if goal.notice}<p class="goal-notice">{goal.notice}</p>{/if}</section>{/if}
 <section class="conversation" aria-hidden="true"></section>
 <section class="tiling-workspace" bind:this={host} aria-label="Tiled workspace">
 {#snippet toolRenderer(p:Pane,meta:any)}
  {@const kind=String(meta.name||p.title).toLowerCase()}
  {@const structured=(()=>{try{return JSON.parse(p.content)}catch{return {}}})()}
  {@const artifact=(()=>{try{return JSON.parse(p.content).artifact||{}}catch{return {}}})()}
  {@const rawContent=(()=>{try{return JSON.parse(p.content).raw||p.content}catch{return p.content}})()}
  {@const args=(()=>{try{return typeof meta.args==='string'?JSON.parse(meta.args):meta.args||{}}catch{return {}}})()}
  {@const command=typeof args==='string'?args:(args.command||args.cmd||args.script||'Command details unavailable')}
  {#if /terminal|shell|exec|command/.test(kind)}<section class="tool-render terminal-render"><h4>Command</h4><code>{command}</code><h4>Output</h4><pre>{rawContent}</pre><p class="tool-meta">{p.status}{meta.exitStatus!==undefined?` · exit ${meta.exitStatus}`:''}{meta.duration?` · ${meta.duration}`:''}{meta.cwd?` · ${meta.cwd}`:''}</p>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else if /read|file/.test(kind)}{@const data=(()=>{try{return JSON.parse(p.content).artifact||JSON.parse(p.content)}catch{return {content:p.content}}})()}{@const source=String(data.content||data.raw||rawContent)}
{@const parsed=(()=>{
 const rows=source.split(/\r?\n/);
 const metadata:Record<string,string>={};
 let start=0;

 if(/^path:\s/.test(rows[0]||'')){
  while(start<rows.length){
   const m=rows[start].match(/^(path|lines|file_bytes|offset|next_offset|truncated|unchanged|content_omitted):\s*(.*)$/);
   if(!m){if(/^\s*\d+\s*[|:]/.test(rows[start]))break;start++;continue}
   metadata[m[1]]=m[2];
   start++;
  }
 }

 const body=rows.slice(start);
 const numbered=/^\s*\d+\s*[|:]/.test(body[0]||'');
 const offset=Number(metadata.offset||data.offset||1);

 const lines=numbered
  ? body.map((line:string)=>{
    const m=line.match(/^\s*(\d+)\s*[|:]\s?(.*)$/);
    return m?{number:m[1],text:m[2]}:{number:'',text:line};
   })
  : body.map((text:string,i:number)=>({
    number:String(offset+i),text
   }));

 return {metadata,lines};
})()}
{@const lines=parsed.lines}
{@const language=(()=>{const ext=String(data.path||p.title).split('.').pop()?.toLowerCase()||'';return ({go:'go',ts:'typescript',tsx:'typescript',js:'javascript',jsx:'javascript',py:'python',json:'json',html:'xml',xml:'xml',css:'css',sh:'bash',yaml:'yaml',yml:'yaml',rs:'rust'} as Record<string,string>)[ext]||'plaintext'})()}<section class="tool-render file-render"><h4>{parsed.metadata.path||data.path||p.title}</h4>
{#if parsed.metadata.lines}
 <small>Lines {lines[0]?.number}–{lines[lines.length-1]?.number} of {parsed.metadata.lines}</small>
{/if}<pre class="code-lines hljs">{#each lines as line}<span class="code-line"><i>{line.number}</i><code>{@html hljs?hljs.highlight(line.text,{language,ignoreIllegals:true}).value:markdown.utils.escapeHtml(line.text)}</code></span>{/each}</pre>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else if /patch|edit/.test(kind)}<section class="tool-render diff-render"><pre>{#each String(artifact.diff||rawContent).split('\n') as line}<span class:added={line.startsWith('+')} class:removed={line.startsWith('-')}>{line}</span>{/each}</pre>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else if /search/.test(kind)}<section class="tool-render search-render"><h4>Search results</h4><pre>{p.content}</pre>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else if /extract|web/.test(kind)}<section class="tool-render extract-render"><h4>Extracted content</h4><div class="markdown">{@html renderMarkdown(p.content)}</div>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else if /subagent|agent/.test(kind)||structured.agent||structured.agent_id}{@const agent=meta.agent||artifact.agent||artifact.agent_id||artifact.name||structured.agent||structured.agent_id||structured.name||'Subagent'}<section class="tool-render subagent-render"><h4>{agent}</h4><p>{meta.activity||artifact.activity||structured.activity||p.status} · {meta.progress||artifact.progress||structured.progress||''}</p><pre>{structured.output||rawContent}</pre>{#if p.content!==rawContent}<details><summary>Raw tool output</summary><pre>{p.content}</pre></details>{/if}</section>
  {:else}<section class="tool-render"><pre>{p.content}</pre></section>{/if}
 {/snippet}
 {#each visiblePanes as p,idx (p.id)}
 <article class:chat-pane={p.id==='chat'} class:focused={maximized===p.id} class="pane" style={maximized===p.id?'inset:5px;width:auto;height:auto;z-index:10':`left:${(rects[p.id]?.x||0)+6}px;top:${(rects[p.id]?.y||0)+6}px;width:max(0px,${rects[p.id]?.width||300}px - 12px);height:max(0px,${rects[p.id]?.height||200}px - 12px);z-index:1`}>
 <header class="pane-head"><span class="pane-dot"></span><strong>{p.title}</strong>{#if p.kind==='chat'}<button class="terminal-icon-button" aria-label="Open personal terminal" title="Open personal terminal" onclick={openPersonalTerminal}><svg aria-hidden="true" viewBox="0 0 20 20"><rect x="2.5" y="3.5" width="15" height="13" rx="2"/><path d="m6 8 2.3 2-2.3 2M10.5 12h3.5"/></svg></button>{/if}{#if p.kind==='personal-terminal'}<span class="terminal-session-note">This terminal is tied to this session and closes when you switch sessions.</span><button aria-label="Close personal terminal" title="Close terminal" onclick={()=>closePersonalTerminal(p.id)}>×</button>{/if} {#if p.status!=='running'&&p.id!=='chat'&&p.id!=='todo'&&p.kind!=='personal-terminal'}<span class={`pane-status ${p.status}`}>{statusLabel(p.status)}</span>{/if}<span class="pane-kind">{p.kind}</span><button title="Move left" onclick={()=>movePane(p.id,-1)}>←</button><button title="Move right" onclick={()=>movePane(p.id,1)}>→</button><button aria-label={p.pinned?'Unpin '+p.title:'Pin '+p.title} title={p.pinned?'Unpin':'Pin'} onclick={()=>{workspace.pin(p.id,!p.pinned);workspace.panes=[...workspace.panes]}}>{p.pinned?'◆':'◇'}</button><button title="Maximize or restore" onclick={()=>toggleMax(p.id)}>{maximized===p.id?'▢':'□'}</button></header>
 <div class="pane-content" onscroll={p.kind==='chat'?onConversationScroll:undefined}>{#if p.kind==='chat'}{#if transcriptContext}<div class="transcript-context" role="status"><span>Showing a limited history window around the search result.</span><button onclick={returnToLatestMessages}>Return to latest messages</button></div>{/if}{#if hasOlder}<button class="load-older" onclick={loadOlderMessages} disabled={loadingOlder}>{loadingOlder?'Loading…':'Load older messages'}</button>{/if}{#each messages.filter(m=>m.role!=='assistant'||!!m.content?.trim()||!!m.tool_calls?.length) as m}<div class={`pane-line ${m.role}`}>{#if m.role==='tool'}
 <span class="tool-status"
  class:running={m.content==='Running…'}
  class:failed={m.content==='Failed'}
  class:cancelled={m.content==='Cancelled'}>
  {m.content==='Running…'?'◌':m.content==='Failed'?'×':m.content==='Cancelled'?'⊘':'✓'}
 </span>
 <span class="tool-label">{m.name||'Tool'}</span>
 <span class="tool-summary">{m.content}</span>
{:else if m.role==='reasoning'}
 <button class="reasoning-toggle"
  aria-expanded={reasoningExpanded(m)}
  onclick={()=>toggleReasoning(m)}>
  <span>{reasoningExpanded(m)?'▾':'▸'}</span>
  {reasoningLabel(m)}
 </button>
 {#if reasoningExpanded(m)}
  <div class="reasoning-content">{m.content}</div>
 {/if}
{:else if m.role==='goal_verdict'}
 <button class="reasoning-toggle goal-verdict-toggle" aria-expanded={verdictExpanded(m)} onclick={()=>toggleVerdict(m)}>
  <span>{verdictExpanded(m)?'▾':'▸'}</span>
  {verdictLabel(m)}
 </button>
 {#if verdictExpanded(m)}
  <div class="reasoning-content goal-verdict-content">{verdictBody(m)}</div>
 {/if}
{:else if m.role==='assistant'}
 <div class="markdown">{@html renderMarkdown(m.content||'')}</div>
{:else}
 {m.content}
{/if}</div>{/each}<div class="pane-bottom" bind:this={bottom}></div>{:else if p.kind==='personal-terminal'}<div class="personal-terminal-bar"><button onclick={()=>copyTerminalSelection(p.id)}>Copy selection</button><button onclick={()=>pasteTerminal(p.id)}>Paste</button><button class="terminal-close" onclick={()=>closePersonalTerminal(p.id)}>Close terminal</button></div><div class="personal-terminal-host" use:mountPersonalTerminal={p.id}></div>{:else if p.id==='todo'}
 {@const items=todoItems(p.content)}
 {@const completed=items.filter(t=>t.status==='completed').length}{@const active=items.filter(t=>t.status==='in_progress').length}
 {#if items.length}
  <div class="todo-progress-label">
   <span>Tasks</span>
   <span>{completed}/{items.length} completed{active?` · ${active} in progress`:''}</span>
  </div>
  <div class="todo-progress">
   <div style:width={`${completed/items.length*100}%`}></div>
  </div>
  {#each items as task, index (`${task.id}:${index}`)}
   <div class={`todo-item ${task.status}`}>
    <span class="todo-symbol">{todoSymbol(task.status)}</span>
    <span>{task.content||''}</span>
   </div>
  {/each}
 {:else}
  <div class="todo-empty">No tasks yet.</div>
 {/if}{:else}{@render toolRenderer(p,toolMeta[p.id]||{})}{/if}</div>{#if p.kind==='chat'}{#if interactions.length}<div class="interactions">{#each interactions as i}<div class="interaction"><div class="interaction-copy"><strong>{i.Kind==='approval'?'Permission requested':'Question'}</strong><p>{i.Reason||i.ToolName||i.Questions?.[0]?.Question||'Input required'}</p>{#if i.Kind==='approval'}<strong class="approval-tool">{i.ToolName||'Tool details unavailable'}</strong><pre class="approval-arguments">{i.Arguments||'(No arguments provided)'}</pre>{/if}</div>{#if i.Kind==='approval'}<button class="approve" onclick={()=>reply(i,'true')}>Allow</button><button class="deny" onclick={()=>reply(i,'false')}>Deny</button>{:else}{#each i.Questions||[] as q}{#each q.Options||[] as o}<button class="answer-options" onclick={()=>reply(i,o)}>{o}</button>{/each}{/each}<input class="clarify-input" placeholder="Answer" onkeydown={(e)=>{if(e.key==='Enter')reply(i,(e.currentTarget as HTMLInputElement).value)}} />{/if}</div>{/each}</div>{/if}<div class="pane-compose"><textarea bind:value={input} onkeydown={keydown} oninput={onComposerInput} placeholder="Message FeatherAgent…"></textarea>{#if input.startsWith('/')&&suggestions().length}<div class="slash-menu" role="listbox" aria-label="Slash commands">{#each suggestions() as c,i}<button class:active={i===paletteIndex} role="option" aria-selected={i===paletteIndex} onclick={()=>runSlash(c.name)}><span>{c.name}</span><small>{c.description}</small></button>{/each}</div>{/if}<div class="composer-settings">{#if config}<select aria-label="Model" value={config.session_model||''} disabled={configBusy} onchange={(e)=>changeConfig('model',(e.currentTarget as HTMLSelectElement).value)}><option value={config.session_model||''}>{config.session_model||'Model'}</option>{#each [...new Set(Object.values(config.subagents||{}).map((p:any)=>p.model).filter(Boolean))] as model}<option value={model}>{model}</option>{/each}</select><select aria-label="Reasoning effort" value={config.session_effort||''} disabled={configBusy} onchange={(e)=>changeConfig('effort',(e.currentTarget as HTMLSelectElement).value)}>{#each ['none','low','medium','high','xhigh'] as value}<option value={value}>{value}</option>{/each}</select><select aria-label="Permission mode" value={config.session_permission||'manual'} disabled={configBusy} onchange={(e)=>changeConfig('permission',(e.currentTarget as HTMLSelectElement).value)}>{#each ['plan','manual','auto','bypass'] as value}<option value={value}>{value}</option>{/each}</select>{/if}</div>{#if contextUsage?.WindowTokens||contextUsage?.window_tokens}{@const used=contextUsage.UsedTokens??contextUsage.used_tokens??0}{@const maximum=contextUsage.WindowTokens??contextUsage.window_tokens}<div class="context-utilization" aria-label={`Context ${formatTokens(used)} of ${formatTokens(maximum)} tokens, ${Math.round(used/maximum*100)} percent`}><span>Context <strong>{formatTokens(used)}</strong> / {formatTokens(maximum)} tokens</span><strong>{Math.round(used/maximum*100)}%</strong><div class="context-track"><span style:width={`${Math.min(100,used/maximum*100)}%`}></span></div></div>{/if}<div class="composer-tools"><span class="composer-hint">Enter to send · Shift+Enter newline</span>{#if busy}<button class="stop" onclick={cancel}>Stop</button>{:else}<button class="send" disabled={!input.trim()} onclick={send}>Send</button>{/if}</div></div>{/if}
 {#if p.status==='running'&&p.id!=='chat'}<span class="pane-running">LIVE</span>{/if}
 </article>
 {#if idx===0}<div class="split-handles">{#each handles.map(h=>({...h,style:`left:${h.x}px;top:${h.y}px;width:${h.width}px;height:${h.height}px`})) as h}<div class="split-handle" role="slider" tabindex="0" aria-label={`Resize ${h.axis==='horizontal'?'vertical':'horizontal'} pane divider`} aria-orientation={h.axis==='horizontal'?'vertical':'horizontal'} aria-valuemin="0" aria-valuemax={h.axis==='horizontal'?window.innerWidth:window.innerHeight} aria-valuenow={h.axis==='horizontal'?h.x:h.y} style={h.style} onkeydown={(e)=>resizeKeydown(h.id,e)} onpointerdown={(e)=>resize(h.id,e)}></div>{/each}</div>{/if}
 {/each}</section>
 {#if error}<div class="error-toast" role="alert" aria-live="assertive"><span aria-hidden="true">!</span>{error}<button aria-label="Dismiss error" onclick={()=>error=''}>×</button></div>{/if}{#if notice}<div class="notice-toast" role="status" aria-live="polite"><span aria-hidden="true">✓</span>{notice}<button aria-label="Dismiss notice" onclick={()=>notice=''}>×</button></div>{/if}</main>
</div>
{#if newSessionOpen}<div class="modal-backdrop"><dialog class="settings-panel" open aria-modal="true" aria-label="New session" tabindex="-1" bind:this={newSessionDialog} use:modalFocus><h2>New session</h2><label>Working directory<input aria-label="Working directory" bind:value={newDir} placeholder="/path/to/project" /></label><button onclick={chooseDirectory}>Choose directory…</button><div>Recent directories</div>{#each recentDirs as dir}<button onclick={()=>newDir=dir}>{dir}</button>{/each}{#if directoryError}<p role="alert">{directoryError}</p>{/if}<button onclick={()=>newSessionOpen=false}>Cancel</button><button onclick={createInDirectory}>Create session</button></dialog></div>{/if}
 {#if settingsOpen}<div class="modal-backdrop"><dialog class="settings-panel" open aria-modal="true" aria-label="Settings" tabindex="-1" bind:this={settingsDialog} use:modalFocus><header><h2>Settings</h2><button onclick={closeSettings}>×</button></header><label>Configuration scope<select aria-label="Configuration scope" value={settingsScope} onchange={(e)=>{const next=e.currentTarget.value;if(settingsChanged()){pendingScope=next;showDiscardConfirmation();return}settingsScope=next;settingsDraft=null;loadSettings()}}><option value="project">Project</option><option value="global">Global</option></select></label>{#if settingsError}<p role="alert">{currentSettingsError()}</p>{/if}{#if settingsDraft}<p class="settings-save-state">{settingsChanged()?'Unsaved changes':'Saved'}</p>{#if !validDraft()&&draftIssues().length}<ul class="settings-validation" role="status">{#each draftIssues() as issue}<li>{issue}</li>{/each}</ul>{/if}<nav class="settings-categories" aria-label="Settings categories">{#each ['General','Providers','Models and subagents','Context and efficiency','Tools and MCP'] as category}<button class:active={settingsCategory===category} onclick={()=>settingsCategory=category}>{category}</button>{/each}</nav>
 {#if settingsCategory==='General'}<label>Default permission mode<select aria-label="Default permission mode" bind:value={settingsDraft.permissions.mode}><option value="manual">Manual</option><option value="plan">Plan</option><option value="auto">Auto</option><option value="bypass">Bypass</option></select></label><label>Maximum visible panes<input aria-label="Maximum visible panes" type="number" min="0" max="32" bind:value={settingsDraft.max_panes} /></label><label>Default model profile<select aria-label="Default model profile" bind:value={settingsDraft.models.main}>{#each Object.keys(settingsDraft.subagents||{}) as name}<option value={name}>{settingsDraft.subagents[name]._name||name}</option>{/each}</select></label><label>Default reasoning effort<select aria-label="Default reasoning effort" value={defaultEffort} onchange={(e)=>setDefaultEffort(e.currentTarget.value)}>{#each ['none','low','medium','high','xhigh'] as effort}<option value={effort}>{effort}</option>{/each}</select></label><label>Goal judge model<input aria-label="Goal judge model" placeholder="Use main model" bind:value={settingsDraft.goal.judge_model} /></label><label>Goal maximum judging rounds<input aria-label="Goal maximum judging rounds" type="number" min="0" step="1" bind:value={settingsDraft.goal.max_rounds} /></label><small>Leave the judge model empty to use the main agent model. Zero rounds means unlimited.</small>
 {:else if settingsCategory==='Providers'}<button onclick={addProvider}>Add provider</button>{#each Object.entries(settingsDraft.providers||{}) as entry ((entry[1] as any)._id||entry[0])}{@const name=entry[0]}{@const provider:any=entry[1]}<fieldset class="settings-card"><legend>{provider._name||name}</legend><label>Provider name<input aria-label="Provider name" value={provider._name||name} oninput={(e)=>{provider._name=e.currentTarget.value}} /></label><label>Base URL<input aria-label="Base URL" bind:value={provider.base_url} /></label><label>API key environment variable<input aria-label="API key environment variable" bind:value={provider.api_key_env} autocomplete="off" /></label><small>Enter an environment variable name only. API key values are never stored or displayed here.</small><button onclick={()=>removeProvider(name)}>Remove provider</button></fieldset>{/each}
 {:else if settingsCategory==='Models and subagents'}<p>Named profiles provide model roles and subagent settings.</p><button onclick={addProfile}>Add profile</button>{#each Object.entries(settingsDraft.subagents||{}) as entry ((entry[1] as any)._id||entry[0])}{@const name=entry[0]}{@const p:any=entry[1]}<fieldset class="settings-card"><legend>{p._name||name}</legend><label>Profile name<input aria-label="Profile name" value={p._name||name} oninput={(e)=>{p._name=e.currentTarget.value}} /></label><label>Provider<select aria-label="Provider for {name}" value={p.provider||''} onchange={(e)=>p.provider=e.currentTarget.value}><option value="">Default</option>{#each Object.keys(settingsDraft.providers||{}) as provider}<option value={provider}>{settingsDraft.providers[provider]._name||provider}</option>{/each}</select></label><label>Model<input aria-label="Model for {name}" bind:value={p.model} /></label><label>Reasoning effort<select aria-label="Effort for {name}" bind:value={p.effort}>{#each ['none','low','medium','high','xhigh'] as effort}<option value={effort}>{effort}</option>{/each}</select></label><label>Context window tokens<input type="number" min="0" aria-label="Context window for {name}" bind:value={p.context_window} /></label><label>Maximum output tokens<input type="number" min="0" aria-label="Maximum output for {name}" bind:value={p.max_output_tokens} /></label><label>Input price per million tokens<input type="number" min="0" step="any" aria-label="Input price for {name}" bind:value={p.input_per_mtok} /></label><label>Output price per million tokens<input type="number" min="0" step="any" aria-label="Output price for {name}" bind:value={p.output_per_mtok} /></label><label>Cached input price per million tokens<input type="number" min="0" step="any" aria-label="Cached price for {name}" bind:value={p.cached_per_mtok} /></label><label>Subagent description<textarea aria-label="Description for {name}" bind:value={p.description}></textarea></label><button onclick={()=>removeProfile(name)}>Remove profile</button></fieldset>{/each}{#each Object.entries(settingsDraft.models||{}) as entry (entry[0])}{@const role=entry[0]}<label>Model role: {role}<select aria-label="Profile for role {role}" bind:value={settingsDraft.models[role]}>{#each Object.keys(settingsDraft.subagents||{}) as name}<option value={name}>{settingsDraft.subagents[name]._name||name}</option>{/each}</select></label>{/each}
 {:else if settingsCategory==='Context and efficiency'}<label>Context window fallback<input type="number" min="0" aria-label="Context window tokens" bind:value={settingsDraft.context.window_tokens} /></label><label>Maximum output tokens fallback<input type="number" min="0" aria-label="Maximum output tokens" bind:value={settingsDraft.context.max_output_tokens} /></label><label>Compact at context fraction<input type="number" min="0" max="1" step="0.01" aria-label="Compact at" bind:value={settingsDraft.context.compact_at} /></label><label>Keep recent messages<input type="number" min="0" aria-label="Keep recent messages" bind:value={settingsDraft.context.keep_recent} /></label><label>Maximum token budget<input type="number" min="0" aria-label="Maximum token budget" bind:value={settingsDraft.budget.max_tokens} /></label><label>Maximum cost budget USD<input type="number" min="0" step="any" aria-label="Maximum cost budget" bind:value={settingsDraft.budget.max_cost_usd} /></label><label>RTK mode<select aria-label="RTK enabled" value={settingsDraft.rtk.enabled===true?'on':settingsDraft.rtk.enabled===false?'off':'auto'} onchange={(e)=>settingsDraft.rtk.enabled=e.currentTarget.value==='auto'?null:e.currentTarget.value==='on'}><option value="auto">Auto</option><option value="on">On</option><option value="off">Off</option></select></label><label>RTK executable path<input aria-label="RTK path" bind:value={settingsDraft.rtk.path} /></label><label>RTK timeout seconds<input type="number" min="0" max="60" aria-label="RTK timeout" bind:value={settingsDraft.rtk.timeout_seconds} /></label><label>Subagent concurrency<input type="number" min="0" max="32" aria-label="Subagent concurrency" bind:value={settingsDraft.subagent_concurrency} /></label>
 {:else}<p>Configure MCP servers using existing environment-variable references for credentials.</p><button onclick={addMcp}>Add MCP server</button>{#each Object.entries(settingsDraft.mcp||{}) as entry ((entry[1] as any)._id||entry[0])}{@const name=entry[0]}{@const server:any=entry[1]}<fieldset class="settings-card"><legend>{server._name||name}</legend><label>Server name<input aria-label="MCP server name" value={server._name||name} oninput={(e)=>server._name=e.currentTarget.value} /></label><label>Description<input aria-label="MCP description" bind:value={server.description} oninput={()=>settingsError=''} /></label><label>Enabled<input type="checkbox" aria-label="MCP enabled" checked={server.enabled!==false} onchange={(e)=>{server.enabled=e.currentTarget.checked;settingsError=''}} /></label><label>Transport<select aria-label="MCP transport" bind:value={server.transport} onchange={()=>settingsError=''}><option value="stdio">stdio</option><option value="http">http</option></select></label>{#if server.transport==='stdio'}<label>Command<input aria-label="MCP command" bind:value={server.command} oninput={()=>settingsError=''} /></label><label>Arguments (one per line)<textarea aria-label="MCP arguments" value={(server.args||[]).join('\n')} oninput={(e)=>server.args=e.currentTarget.value.split('\n').filter(Boolean)}></textarea></label>{:else}<label>URL<input aria-label="MCP URL" bind:value={server.url} oninput={()=>settingsError=''} /></label>{/if}<label>Timeout seconds<input type="number" min="0" max="300" aria-label="MCP timeout" bind:value={server.timeout_seconds} /></label><button onclick={()=>removeMcp(name)}>Remove server</button></fieldset>{/each}<h3>Tool configuration</h3><p>Tool availability is provided by the current runtime and MCP servers. No separate persisted tool registry exists.</p>{/if}
 <details class="advanced-settings" open={advancedOpen} ontoggle={(e)=>advancedOpen=(e.currentTarget as HTMLDetailsElement).open}><summary>Advanced JSON editor</summary><label>Configuration JSON<textarea aria-label="Advanced configuration JSON" value={JSON.stringify(settingsDraft,null,2)} oninput={(e)=>{try{settingsDraft=JSON.parse(e.currentTarget.value);settingsError=''}catch{settingsError='Configuration JSON is invalid'}}}></textarea></label></details>
{/if}<button disabled={!settingsChanged()||!validDraft()} onclick={saveSettings}>Save settings</button><button onclick={closeSettings}>Close</button>{#if discardPending}<div class="discard-confirm" role="alertdialog" aria-modal="true" aria-label="Discard unsaved settings" aria-describedby="discard-settings-description"><p id="discard-settings-description">Discard unsaved changes?</p><button onclick={keepEditing}>Keep editing</button><button onclick={confirmDiscard}>Discard changes</button></div>{/if}</dialog></div>{/if}
