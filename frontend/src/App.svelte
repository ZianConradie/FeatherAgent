<script lang="ts">
 import { onMount } from 'svelte';
 import { Events } from '@wailsio/runtime';
 import './app.css';
 import {Workspace,toolKind,layoutRects,splitBounds,type Pane,type Axis} from './lib/workspace';
 import * as Desktop from '../bindings/github.com/featheragent/featheragent/internal/desktop/backend';
 type Session={ID:string;WorkingDir:string;CreatedAt:string};
 type Msg={role:string;content?:string;tool_calls?:{id:string;name:string;arguments:string}[];tool_call_id?:string;name?:string};
 type Inter={ID:string;Kind:string;ToolName:string;Reason:string;Questions:{Question:string;Options:string[]}[]};
 let workspace=new Workspace(); let host:HTMLElement; let rects=layoutRects(workspace.root,1200,700); let maximized=''; let paneOrder:string[]=[]; let resizeObs:ResizeObserver|null=null; let timer:ReturnType<typeof setInterval>;
 function relayout(){if(host){rects=layoutRects(workspace.root,host.clientWidth,host.clientHeight);if(maximized&&!workspace.panes.some(p=>p.id===maximized))maximized=''}}
 function syncPane(id:string,patch:Partial<Pane>){const p=workspace.findPane(id);if(p)Object.assign(p,patch);workspace.panes=[...workspace.panes]}
 function addTool(id:string,name:string,content='',status:'running'|'complete'|'failed'='running'){workspace.add({id,kind:toolKind(name),title:name||'Tool',content,status});paneOrder=[...paneOrder,id];relayout()}
 function resize(id:string,e:PointerEvent){const bounds=splitBounds(workspace.root,id,host.clientWidth,host.clientHeight);if(!bounds)return;const {node,x,y,width,height}=bounds;const move=(ev:PointerEvent)=>{const ratio=node.axis==='horizontal'?(ev.clientX-host.getBoundingClientRect().left-x)/width:(ev.clientY-host.getBoundingClientRect().top-y)/height;node.ratio=Math.max(.18,Math.min(.82,ratio));workspace.root={...workspace.root};relayout()};const stop=()=>{window.removeEventListener('pointermove',move);window.removeEventListener('pointerup',stop)};window.addEventListener('pointermove',move);window.addEventListener('pointerup',stop,{once:true})}
 function movePane(id:string,dir:-1|1){workspace.move(id,dir);paneOrder=workspace.panes.map(p=>p.id);relayout()}
 function toggleMax(id:string){maximized=maximized===id?'':id}
 function paneHandles(root:any,id:string,w:number,h:number){const b=splitBounds(root,id,w,h);if(!b)return[];const n=b.node;if(n.axis==='horizontal'){const x=b.x+b.width*n.ratio;return[{axis:n.axis,style:`left:${x-3}px;top:${b.y}px;height:${b.height}px`}]};const y=b.y+b.height*n.ratio;return[{axis:n.axis,style:`left:${b.x}px;top:${y-3}px;width:${b.width}px`}]}
 let sessions:Session[]=[];let current:Session|null=null;let workspaceSession='';let lastSequence=0;let messages:Msg[]=[];let interactions:Inter[]=[];let input='';let connected=false;let busy=false;let error='';let activeTurn='';let bottom:HTMLDivElement | undefined = undefined;
 async function refresh(){try{sessions=await Desktop.Sessions();connected=true;if(!current&&sessions.length)await open(sessions[0].ID)}catch(e){error=String(e);connected=false}}
 async function open(id:string){try{const s=await Desktop.OpenSession(id);workspaceSession=id;current=s.session;sessions=s.sessions;lastSequence=s.snapshot.Sequence||0;restoreWorkspace(s);relayout();messages=(s.snapshot.Messages||[]).map((m:any)=>({role:m.Role,content:m.Content,tool_calls:m.ToolCalls,name:m.Name,tool_call_id:m.ToolCallID}));interactions=s.interactions||[];connected=true;activeTurn=s.snapshot.ActiveTurnID||'';busy=!!activeTurn;error='';scroll()}catch(e){error=String(e);connected=false}}
 async function create(){try{const s=await Desktop.NewSession('.');await refresh();await open(s.ID)}catch(e){error=String(e)}}
 async function send(){const text=input.trim();if(!text||!current)return;if(text==='/clear'){workspace.clearTools();paneOrder=workspace.panes.map(p=>p.id);relayout();return}workspace.clearTools();paneOrder=workspace.panes.map(p=>p.id);relayout();input='';messages=[...messages,{role:'user',content:text},{role:'assistant',content:''}];busy=true;try{await Desktop.Send(text);scroll()}catch(e){error=String(e);busy=false}}
 async function cancel(){try{await Desktop.Cancel()}catch(e){error=String(e)}}
 async function reply(i:Inter,value:string){try{await Desktop.Respond(i.ID,[value]);interactions=interactions.filter(x=>x.ID!==i.ID)}catch(e){error=String(e)}}
 function scroll(){setTimeout(()=>bottom?.scrollIntoView?.({behavior:'smooth'}),30)}
 function restoreWorkspace(s:any){const old=workspace;workspace=new Workspace();paneOrder=[];const now=Date.now();for(const record of s.history||[]){const raw=record.ToolResults||[];const rs=raw.length?raw:(record.Type==='tool_result'?[record]:[]);for(const result of rs){const id=JSON.stringify([result.AgentID?`subagent-${result.AgentID}`:(result.TurnID||record.TurnID||''),result.ToolCallID||'']);if(!result.ToolCallID||workspace.findPane(id))continue;const prior=old.findPane(id);const time=Number(new Date(result.At||record.At||now).getTime());const at=prior?.finishedAt||(Number.isFinite(time)?time:now);workspace.add({id,kind:toolKind(result.ToolName||''),title:result.ToolName||'Tool',content:result.Output||result.Error||'',status:'complete',finishedAt:at,expiresAt:prior?.expiresAt||at+300000});paneOrder.push(id)}}
 const snap=s.snapshot||{};const knownCalls=new Set<string>();const finishedCalls=new Set<string>();for(const record of s.history||[]){for(const c of record.Calls||[])knownCalls.add(c.ID||c.Id);for(const r of record.ToolResults||[])finishedCalls.add(r.ToolCallID)}for(const m of snap.Messages||[])for(const c of m.ToolCalls||[]){const call=c.ID||c.id;if(!call||workspace.findPane(JSON.stringify([snap.ActiveTurnID||'',call])))continue;const id=JSON.stringify([snap.ActiveTurnID||'',call]);const running=!!snap.ActiveTurnID&&knownCalls.has(call)&&!finishedCalls.has(call);workspace.add({id,kind:toolKind(c.Name||c.name||''),title:c.Name||c.name||'Tool',content:running?'Running…':'Awaiting result reconstruction',status:running?'running':'complete',...(running?{}:{finishedAt:now,expiresAt:now+300000})});paneOrder.push(id)}
 if(snap.Todo){const task=workspace.findPane('todo');if(task)Object.assign(task,{content:JSON.stringify(snap.Todo,null,2)})}else{const task=workspace.findPane('todo');if(task)Object.assign(task,{content:''})}workspace.panes=[...workspace.panes];}
 onMount(()=>{refresh();const resizeObserver=typeof ResizeObserver!=="undefined"?new ResizeObserver(relayout):null;resizeObs=resizeObserver;if(host)resizeObserver?.observe(host);timer=setInterval(()=>{const before=workspace.panes.map(p=>p.id).join('|');workspace.expire();workspace.panes=[...workspace.panes];if(before!==workspace.panes.map(p=>p.id).join('|'))relayout()},1000);const offState=Events.On('desktop:state',(e:any)=>{const s=e.data;if(s.session?.ID&&workspaceSession&&workspaceSession!==s.session.ID)return;if(s.session?.ID)workspaceSession=s.session.ID;current=s.session;sessions=s.sessions||sessions;lastSequence=s.snapshot.Sequence||0;restoreWorkspace(s);relayout();messages=(s.snapshot.Messages||[]).map((m:any)=>({role:m.Role,content:m.Content,tool_calls:m.ToolCalls,name:m.Name,tool_call_id:m.ToolCallID}));interactions=s.interactions||[];connected=true;activeTurn=s.snapshot.ActiveTurnID||'';busy=!!activeTurn;error='';scroll()});const offEvent=Events.On('desktop:event',(e:any)=>{const v=e.data;if(v.SessionID&&current?.ID!==v.SessionID)return;if(v.Sequence&&v.Sequence<=lastSequence)return;if(v.Sequence)lastSequence=v.Sequence;const a=v.Event||{};if(a.Type==='agent.message.delta'){const ix=lastAssistant();if(ix>=0)messages[ix]={...messages[ix],content:(messages[ix].content||'')+a.Text};else messages=[...messages,{role:'assistant',content:a.Text}];scroll()}else if(a.Type==='agent.reasoning.delta'){messages=[...messages,{role:'reasoning',content:a.Text}]}else if([
  'tool.started',
  'tool.output.delta',
  'tool.artifact',
  'tool.completed',
  'tool.failed',
  'process.exit_output',
  'process.completed',
  'process.failed'
 ].includes(a.Type)||a.Type==='subagent.event'){
  let callID=a.Call?.id;let name=a.Call?.name||a.ToolName||'Tool';let turn=v.TurnID||'';let event=a;let nestedAgent='';
  if(turn.startsWith('subagent-'))turn=turn.slice('subagent-'.length);
  if(a.Type==='subagent.event'){try{const nested=typeof a.Data==='string'?JSON.parse(a.Data):a.Data||{};event=nested.Event||nested;callID=event.Call?.id;name=event.Call?.name||event.ToolName||name;nestedAgent=nested.agent_id||nested.AgentID||nested.AgentId||'';turn=nestedAgent||turn}catch{}}
  if(!callID)return;
  const id=JSON.stringify([turn,callID]);

  if(event.Type==='tool.started'){
   if(!workspace.findPane(id)){
    addTool(id,name,'Running…');
    messages=[...messages,{
     role:'tool',name,content:'Running…',tool_call_id:id
    }];
   }
  }else if(event.Type==='tool.artifact'){
   const pane=workspace.findPane(id);
   if(pane){
    let artifact:any={};
    try{
     artifact=typeof event.Data==='string'?JSON.parse(event.Data):event.Data||{};
    }catch{}
    syncPane(id,{
     title:artifact.path||pane.title,
     content:artifact.diff||artifact.content||JSON.stringify(artifact,null,2)
    });
   }
  }else if(event.Type==='tool.output.delta'||event.Type==='process.exit_output'){
   const pane=workspace.findPane(id);
   if(pane){
    const output=event.Output||event.Text||'';
    const previous=pane.content==='Running…'?'':pane.content;
    syncPane(id,{
     content:event.Type==='process.exit_output'?output:previous+output
    });
   }
  }else if(event.Type==='tool.completed'||event.Type==='tool.failed'||event.Type==='process.completed'||event.Type==='process.failed'){
   if(!workspace.findPane(id))addTool(id,name);

   const pane=workspace.findPane(id);
   const failed=event.Type==='tool.failed'||event.Type==='process.failed';
   const output=event.Output||(failed?
    (typeof event.Err==='string'?event.Err:event.Err?.message||'Tool failed'):'');

   if(pane){
    const hasTerminalOutput=pane.kind==='terminal'&&
     !!pane.content&&pane.content!=='Running…';

    syncPane(id,{
     content:hasTerminalOutput&&!failed?pane.content:
      output||(pane.content==='Running…'?'':pane.content)
    });

    workspace.finish(id,failed);
    workspace.panes=[...workspace.panes];
    relayout();
   }

   const ix=messages.findIndex(m=>m.tool_call_id===id);
   if(ix>=0){
    messages[ix]={...messages[ix],content:output||pane?.content||''};
   }else{
    messages=[...messages,{
     role:'tool',name,content:output||pane?.content||'',tool_call_id:id
    }];
   }
  }

  scroll();
 }else if(a.Type==='todo.updated'){const p=workspace.panes.find(x=>x.kind==='todo');if(p)syncPane(p.id,{content:JSON.stringify(a.Data||a.Text||{},null,2)})}else if(a.Type==='interaction.requested'||a.Type==='clarification.requested'||a.Type==='permission.requested'){Desktop.PendingInteractions().then((x:any)=>interactions=x).catch(()=>{})}else if(['agent.completed','agent.cancelled','agent.failed'].includes(a.Type)){for(const p of [...workspace.panes])if(p.status==='running'&&p.id!=='chat'&&p.id!=='todo')workspace.finish(p.id,a.Type==='agent.failed');workspace.panes=[...workspace.panes];relayout();busy=false;activeTurn='';Desktop.History().then((h:any)=>{messages=(h||[]).flatMap((r:any)=>{if(r.Type==='user_message')return [{role:'user',content:r.Content}];if(r.Type==='assistant_delta')return [{role:'assistant',content:r.Content}];if(r.Type==='reasoning_block')return [{role:'reasoning',content:r.Content}];if(r.Type==='tool_result')return [{role:'tool',name:r.ToolName,content:r.Output||r.Error}];if(r.Type==='tool_calls')return [{role:'assistant',content:r.Content,tool_calls:r.Calls}];return []})}).catch(()=>{})}});const offTurnDone=Events.On('desktop:turn_done',()=>{for(const p of [...workspace.panes])if(p.status==='running'&&p.id!=='chat'&&p.id!=='todo')workspace.finish(p.id);workspace.panes=[...workspace.panes];relayout();busy=false;Desktop.History().then((h:any)=>messages=(h||[]).flatMap((r:any)=>r.Type==='user_message'?[{role:'user',content:r.Content}]:r.Type==='assistant_delta'?[{role:'assistant',content:r.Content}]:r.Type==='reasoning_block'?[{role:'reasoning',content:r.Content}]:r.Type==='tool_result'?[{role:'tool',name:r.ToolName,content:r.Output||r.Error}]:r.Type==='tool_calls'?[{role:'assistant',content:r.Content,tool_calls:r.Calls}]:[])).catch(()=>{})});const offConn=Events.On('desktop:connection',(e:any)=>connected=!!e.data?.connected);const offErr=Events.On('desktop:error',(e:any)=>error=String(e.data));const offInteractions=Events.On('desktop:interactions',(e:any)=>interactions=e.data||[]);return()=>{offState();offEvent();offTurnDone();offConn();offErr();offInteractions();resizeObserver?.disconnect();resizeObs=null;clearInterval(timer);Desktop.Close()}});

 function lastAssistant(){for(let i=messages.length-1;i>=0;i--)if(messages[i].role==='assistant')return i;return -1}
 function keydown(e:KeyboardEvent){if(e.key==='Enter'&&!e.shiftKey){e.preventDefault();send()}}
</script>
<svelte:head><title>FeatherAgent</title><meta name="description" content="FeatherAgent coding assistant" /></svelte:head>
<div class="shell">
 <aside class="sidebar"><div class="brand"><div class="mark">F</div><div><strong>FeatherAgent</strong><small>LOCAL WORKSPACE</small></div></div><button class="new-session" onclick={create}><span>＋</span> New session <kbd>⌘ N</kbd></button><div class="section-label">SESSIONS <button aria-label="Refresh sessions" onclick={refresh}>↻</button></div><div class="session-list">{#each sessions as s}<button class:chosen={current?.ID===s.ID} class="session" onclick={()=>open(s.ID)}><span class="session-dot"></span><span class="session-title">{s.WorkingDir.split('/').filter(Boolean).at(-1)||'Workspace'}</span><small>{new Date(s.CreatedAt).toLocaleDateString()}</small></button>{/each}{#if sessions.length===0}<p class="empty-side">Your sessions appear here.</p>{/if}</div><div class="sidebar-bottom"><div class:online={connected} class="connection-dot"></div><span>{connected?'Gateway connected':'Reconnecting…'}</span><button class="icon-button" title="Refresh" onclick={refresh}>⟳</button></div></aside>
 <main class="workspace"><header class="topbar"><div class="breadcrumbs"><span class="crumb">Workspace</span><span class="slash">/</span><strong>{current?.WorkingDir.split('/').filter(Boolean).at(-1)||'New conversation'}</strong></div><div class="top-status"><span class:online={connected} class="status-led"></span>{connected?'Connected to local gateway':'Connection recovering'}<span class="divider"></span><span class="model">FeatherAgent <i>LOCAL</i></span></div></header>
 <section class="conversation" aria-hidden="true"></section>
 <section class="tiling-workspace" bind:this={host} aria-label="Tiled workspace">
 {#each workspace.panes as p,idx (p.id)}
 <article class:chat-pane={p.id==='chat'} class:focused={maximized===p.id} class="pane" style={maximized===p.id?'inset:5px;width:auto;height:auto;z-index:10':`left:${rects[p.id]?.x||0}px;top:${rects[p.id]?.y||0}px;width:${rects[p.id]?.width||300}px;height:${rects[p.id]?.height||200}px;z-index:1`}>
 <header class="pane-head"><span class="pane-dot"></span><strong>{p.title}</strong><span class="pane-kind">{p.kind}</span><button title="Move left" onclick={()=>movePane(p.id,-1)}>←</button><button title="Move right" onclick={()=>movePane(p.id,1)}>→</button><button title={p.pinned?'Unpin':'Pin'} onclick={()=>{workspace.pin(p.id,!p.pinned);workspace.panes=[...workspace.panes]}}>{p.pinned?'◆':'◇'}</button><button title="Maximize or restore" onclick={()=>toggleMax(p.id)}>{maximized===p.id?'▢':'□'}</button></header>
 <div class="pane-content">{#if p.kind==='chat'}{#each messages as m}<div class={`pane-line ${m.role}`}>{#if m.role==='tool'}<b>{m.name}: </b>{/if}{m.content}</div>{/each}<div class="pane-bottom" bind:this={bottom}></div>{:else if p.kind==='todo'}<div class="todo-empty">Persistent task pane · gateway state</div><pre>{p.content}</pre>{:else}<pre>{p.content}</pre>{/if}</div>{#if p.kind==='chat'}{#if interactions.length}<div class="interactions">{#each interactions as i}<div class="interaction"><div class="interaction-copy"><strong>{i.Kind==='approval'?'Permission requested':'Question'}</strong><p>{i.Reason||i.ToolName||i.Questions?.[0]?.Question||'Input required'}</p></div>{#if i.Kind==='approval'}<button class="approve" onclick={()=>reply(i,'true')}>Allow</button><button class="deny" onclick={()=>reply(i,'false')}>Deny</button>{:else}{#each i.Questions||[] as q}{#each q.Options||[] as o}<button class="answer-options" onclick={()=>reply(i,o)}>{o}</button>{/each}{/each}<input class="clarify-input" placeholder="Answer" onkeydown={(e)=>{if(e.key==='Enter')reply(i,(e.currentTarget as HTMLInputElement).value)}} />{/if}</div>{/each}</div>{/if}<div class="pane-compose"><textarea bind:value={input} onkeydown={keydown} placeholder="Message FeatherAgent…"></textarea><div class="composer-tools"><span class="composer-hint">Enter to send · Shift+Enter newline</span>{#if busy}<button class="stop" onclick={cancel}>Stop</button>{:else}<button class="send" disabled={!input.trim()} onclick={send}>Send</button>{/if}</div></div>{/if}
 {#if p.status==='running'}<span class="pane-running">LIVE</span>{/if}
 </article>
 {#if idx>1}<div class="split-handles">{#each paneHandles(workspace.root,p.id,host?.clientWidth||0,host?.clientHeight||0) as h}<div class="split-handle" role="separator" aria-orientation={h.axis==='horizontal'?'vertical':'horizontal'} style={h.style} onpointerdown={(e)=>resize(p.id,e)}></div>{/each}</div>{/if}
 {/each}</section>
 {#if error}<div class="error-toast"><span>!</span>{error}<button onclick={()=>error=''}>×</button></div>{/if}</main>
</div>
