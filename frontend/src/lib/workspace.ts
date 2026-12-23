export type Axis='horizontal'|'vertical';
export type PaneKind='chat'|'todo'|'terminal'|'personal-terminal'|'file'|'tool';
export type PaneStatus='running'|'complete'|'failed'|'cancelled';
export type Pane={id:string;kind:PaneKind;title:string;content:string;status:PaneStatus;protected?:boolean;pinned?:boolean;subagent?:boolean;finishedAt?:number;expiresAt?:number};
export type LayoutNode={kind:'leaf';id:string}|{kind:'split';axis:Axis;ratio:number;first:LayoutNode;second:LayoutNode};
export const MAX_VISIBLE=8,RETENTION_MS=300_000; export function leaves(n:LayoutNode):string[]{return n.kind==='leaf'?[n.id]:[...leaves(n.first),...leaves(n.second)]} export function splitLargest(root:LayoutNode,id:string,axis?:Axis,width=1200,height=700):LayoutNode{
 const ids=leaves(root);if(ids.includes(id))return root;
 if(root.kind==='leaf'&&root.id==='chat'){
  return {
   kind:'split',axis:axis||(width>=height?'horizontal':'vertical'),
   ratio:id==='todo'?.75:.72,
   first:root,second:{kind:'leaf',id}
  };
 }
 if(id==='todo'&&root.kind==='split'&&
    root.first.kind==='leaf'&&root.first.id==='chat'){
  return {...root,second:{
   kind:'split',axis:'vertical',ratio:.25,
   first:{kind:'leaf',id},second:root.second
  }};
 }

 if(ids.length===2 && ids.includes('chat') && ids.includes('todo')
     && root.kind==='split' && root.first.kind==='leaf'
     && root.first.id==='chat' && root.second.kind==='leaf'
     && root.second.id==='todo'){
  return {...root,ratio:root.ratio===.75?.6:root.ratio,
   second:{kind:'split',axis:axis||'vertical',ratio:.25,
    first:root.second,second:{kind:'leaf',id}}};
 }
 const rects=layoutRects(root,width,height);
 const tools=ids.filter(k=>k!=='todo'&&k!=='chat');
 const candidates=tools.length?tools:ids.filter(k=>k!=='todo');
 const target=candidates.reduce((best,k)=>area(rects[k])>area(rects[best])?k:best,candidates[0]||ids[0]);
 const direction=axis||(rects[target].width>=rects[target].height?'horizontal':'vertical');
 const extent=direction==='horizontal'?rects[target].width:rects[target].height;const ratio=Math.max(.2,Math.min(.8,direction==='horizontal'?.62:.5));
 function add(n:LayoutNode):LayoutNode{return n.kind==='leaf'?(n.id===target?{kind:'split',axis:direction,ratio,first:n,second:{kind:'leaf',id}}:n):{...n,first:add(n.first),second:add(n.second)}}return add(root)
} export function rearrange(root:LayoutNode,id:string,direction:-1|1):LayoutNode{
 const ids=leaves(root),i=ids.indexOf(id),j=i+direction;if(i<0||j<0||j>=ids.length)return root;
 [ids[i],ids[j]]=[ids[j],ids[i]];
 // Exchange leaf identities in-place in the tree so split geometry itself follows the reordered panes.
 const old=leaves(root);const values=new Map(old.map((x,k)=>[x,ids[k]]));
 function swap(n:LayoutNode):LayoutNode{return n.kind==='leaf'?{kind:'leaf',id:values.get(n.id)||n.id}:{...n,first:swap(n.first),second:swap(n.second)}}
 return swap(root)
} export function splitBounds(root:LayoutNode,id:string,width:number,height:number){
 let found:{node:Extract<LayoutNode,{kind:'split'}>;x:number;y:number;width:number;height:number}|undefined;
 function walk(n:LayoutNode,x:number,y:number,w:number,h:number):boolean{if(n.kind==='leaf')return n.id===id;const min=n.axis==='horizontal'?160:120;const extent=n.axis==='horizontal'?w:h;const f=extent>=2*min?Math.max(min/extent,Math.min(1-min/extent,n.ratio)):Math.max(.08,Math.min(.92,n.ratio));let fw=n.axis==='horizontal'?w*f:w,fh=n.axis==='vertical'?h*f:h,sx=n.axis==='horizontal'?x+fw:x,sy=n.axis==='vertical'?y+fh:y;let a=walk(n.first,x,y,fw,fh),b=walk(n.second,sx,sy,n.axis==='horizontal'?w-fw:w,n.axis==='vertical'?h-fh:h);if(a||b){found={node:n,x,y,width:w,height:h};return true}return false}
 walk(root,0,0,width,height);return found
}
function area(r:{width:number;height:number}){return r.width*r.height} export function splitRatio(n:Extract<LayoutNode,{kind:'split'}>,width:number,height:number){const extent=n.axis==='horizontal'?width:height;const minimum=n.axis==='horizontal'?160:120;if(extent<2*minimum)return Math.max(.08,Math.min(.92,n.ratio));return Math.max(minimum/extent,Math.min(1-minimum/extent,n.ratio))} export function splitHandleBounds(root:LayoutNode,id:string,width:number,height:number){
 function walk(n:LayoutNode,path:string,x:number,y:number,w:number,h:number):{node:Extract<LayoutNode,{kind:'split'}>;x:number;y:number;width:number;height:number}|undefined{
  if(n.kind==='leaf')return undefined;
  if(path===id)return {node:n,x,y,width:w,height:h};
  const r=splitRatio(n,w,h);
  if(n.axis==='horizontal'){
   return walk(n.first,path+'/0',x,y,w*r,h)||
          walk(n.second,path+'/1',x+w*r,y,w*(1-r),h);
  }
  return walk(n.first,path+'/0',x,y,w,h*r)||
         walk(n.second,path+'/1',x,y+h*r,w,h*(1-r));
 }
 return walk(root,'root',0,0,width,height);
}
 export function layoutHandles(root:LayoutNode,width:number,height:number){
 const result:{id:string;axis:Axis;x:number;y:number;width:number;height:number}[]=[];
 function walk(n:LayoutNode,path:string,x:number,y:number,w:number,h:number){
  if(n.kind==='leaf')return;
  const r=splitRatio(n,w,h);
  if(n.axis==='horizontal'){
   const sx=x+w*r;
   result.push({id:path,axis:n.axis,x:sx-5,y,width:10,height:h});
   walk(n.first,path+'/0',x,y,w*r,h);
   walk(n.second,path+'/1',sx,y,w*(1-r),h);
  }else{
   const sy=y+h*r;
   result.push({id:path,axis:n.axis,x,y:sy-5,width:w,height:10});
   walk(n.first,path+'/0',x,y,w,h*r);
   walk(n.second,path+'/1',x,sy,w,h*(1-r));
  }
 }
 walk(root,'root',0,0,width,height);
 return result;
} export function layoutRects(root:LayoutNode,width:number,height:number){const out:Record<string,{x:number;y:number;width:number;height:number}>={};function go(n:LayoutNode,x:number,y:number,w:number,h:number){if(n.kind==='leaf'){out[n.id]={x,y,width:w,height:h};return}const f=splitRatio(n,w,h);if(n.axis==='horizontal'){go(n.first,x,y,w*f,h);go(n.second,x+w*f,y,w*(1-f),h)}else{go(n.first,x,y,w,h*f);go(n.second,x,y+h*f,w,h*(1-f))}}go(root,0,0,width,height);return out}

export class Workspace {
 panes:Pane[]=[{id:'chat',kind:'chat',title:'Conversation',content:'',status:'running',protected:true}];root:LayoutNode={kind:'leaf',id:'chat'};queue:Pane[]=[];max=MAX_VISIBLE;private retired=new Set<string>();
 private width=1200;
 private height=700;
 setViewport(width:number,height:number){
  if(width>0&&height>0){this.width=width;this.height=height}
 }
 add(p:Pane,axis?:Axis){
  this.expire();
  const existing=this.findPane(p.id);
  if(existing){
   // Duplicate lifecycle events must not reset a running pane or regress a
   // finished pane back to running or into a different terminal state.
   if(existing.status!=='running'){
    if(p.status==='running'||p.status!==existing.status)return;
    if(this.panes.includes(existing))return;
    const finishedAt=existing.finishedAt,expiresAt=existing.expiresAt;
    Object.assign(existing,p);
    if(finishedAt!==undefined)existing.finishedAt=finishedAt;
    if(expiresAt!==undefined)existing.expiresAt=expiresAt;
    return;
   }
   if(existing.status==='running'&&p.status!=='running'){
    const finishedAt=p.finishedAt??Date.now();
    Object.assign(existing,{...p,finishedAt,expiresAt:p.expiresAt??finishedAt+RETENTION_MS});
    this.drain();
    return;
   }
   Object.assign(existing,p);
   return;
  }
  if(this.retired.has(p.id))return;
  if(this.panes.length>=this.max){
   const i=this.eligibleIndex();
   if(i<0){this.enqueue(p);return}
   // Respect an existing queue first; a user-created personal terminal may jump
   // ahead because it is an interactive action rather than background output.
   if(this.queue.length&&p.kind!=='personal-terminal'){this.enqueue(p);this.drain();return}
   this.detach(this.panes[i].id)
  }
  this.panes.push(p);
  this.root=splitLargest(this.root,p.id,axis,this.width,this.height)
 }

 private enqueue(p:Pane){
  if(this.queue.some(x=>x.id===p.id))return;
  if(p.id==='todo')this.queue.unshift(p);
  else this.queue.push(p);
 }
 // eligibleIndex finds a completed, unpinned, protected-free tool pane that may
 // be evicted. Chat, Todo, personal terminals and running panes are never chosen.
 private eligibleIndex(){
  return this.panes.findIndex(x=>x.id!=='chat'&&x.id!=='todo'&&x.kind!=='personal-terminal'&&!x.protected&&!x.pinned&&x.status!=='running');
 }

 setTodo(content:string,visible:boolean){
  if(!visible){
   this.queue=this.queue.filter(p=>p.id!=='todo');
   if(this.panes.some(p=>p.id==='todo')){
    this.panes=this.panes.filter(p=>p.id!=='todo');
    this.root=prune(this.root,'todo');
    this.drain();
   }
   return;
  }
  const existing=this.findPane('todo');
  if(existing){
   existing.content=content;
   return;
  }
  this.add({
   id:'todo',kind:'todo',title:'Todo',content,
   status:'complete',protected:true,pinned:true
  });
 }
 findPane(id:string){return this.panes.find(x=>x.id===id)||this.queue.find(x=>x.id===id)}
 isRetired(id:string){return this.retired.has(id)}
 update(id:string,patch:Partial<Pane>){
  const p=this.findPane(id);if(!p)return;
  if(p.status!=='running'){
   // Terminal panes keep their status and retention timestamps; late output or
   // duplicate lifecycle events must not rewrite visible completed work.
   if(patch.status!==undefined&&patch.status!==p.status)return p;
   if(this.panes.includes(p)&&('content' in patch||'title' in patch))return p;
   if('finishedAt' in patch||'expiresAt' in patch)return p;
  }
  Object.assign(p,patch);return p;
 }
 private finalize(id:string,status:Exclude<PaneStatus,'running'>,now=Date.now()){
  const p=this.findPane(id);if(!p||p.status!=='running')return p;
  p.status=status;p.finishedAt=now;p.expiresAt=now+RETENTION_MS;this.drain();return p;
 }
 finish(id:string,failed=false,now=Date.now()){return this.finalize(id,failed?'failed':'complete',now)}
 cancel(id:string,now=Date.now()){return this.finalize(id,'cancelled',now)}
 settleRunning(status:Exclude<PaneStatus,'running'>,now=Date.now()){
  for(const p of [...this.panes,...this.queue]){
   if(p.status!=='running'||p.protected||p.subagent||p.id==='chat'||p.id==='todo'||p.kind==='personal-terminal')continue;
   this.finalize(p.id,status,now);
  }
 }
 expire(now=Date.now()){
  for(const p of [...this.panes])if(p.expiresAt&&p.expiresAt<=now&&!p.protected&&!p.pinned)this.detach(p.id);
  this.queue=this.queue.filter(p=>{const expired=!!(p.expiresAt&&p.expiresAt<=now&&!p.protected&&!p.pinned);if(expired)this.retired.add(p.id);return !expired});
  this.drain();
 }
 pin(id:string,value=true){const p=this.findPane(id);if(p)p.pinned=value;if(!value)this.drain()}
 remove(id:string){if(id==='chat'||id==='todo')return;this.detach(id);this.queue=this.queue.filter(p=>p.id!==id);this.drain()}
 private detach(id:string){this.retired.add(id);this.panes=this.panes.filter(p=>p.id!==id);this.root=prune(this.root,id)}
 reorder(ids:string[]){const order=new Map(ids.map((id,i)=>[id,i]));this.panes=[...this.panes].sort((a,b)=>(order.get(a.id)??999)-(order.get(b.id)??999))}
 move(id:string,direction:-1|1){this.root=rearrange(this.root,id,direction);this.panes=[...this.panes].sort((a,b)=>leaves(this.root).indexOf(a.id)-leaves(this.root).indexOf(b.id))}
 clearTools(){
  const clearable=(p:Pane)=>['terminal','file','tool'].includes(p.kind)&&!p.subagent&&p.status!=='running'&&!p.protected&&!p.pinned;
  for(const p of [...this.panes])if(clearable(p))this.detach(p.id);
  this.queue=this.queue.filter(p=>{const clear=clearable(p);if(clear)this.retired.add(p.id);return !clear});
  this.drain();
 }
 private drain(){
  while(this.queue.length){
   if(this.panes.length>=this.max){
    const i=this.eligibleIndex();
    if(i<0)return;
    this.detach(this.panes[i].id);
   }
   const p=this.queue.shift()!;
   this.panes.push(p);
   this.root=splitLargest(this.root,p.id,undefined,this.width,this.height);
  }
 }
}
function prune(n:LayoutNode,id:string):LayoutNode{if(n.kind==='leaf')return n;if(n.first.kind==='leaf'&&n.first.id===id)return n.second;if(n.second.kind==='leaf'&&n.second.id===id)return n.first;if(!leaves(n.first).includes(id))return {...n,second:prune(n.second,id)};if(!leaves(n.second).includes(id))return {...n,first:prune(n.first,id)};return{...n,first:prune(n.first,id),second:prune(n.second,id)}} export function toolKind(name:string):PaneKind{const n=name.toLowerCase();if(/terminal|shell|command|process|exec/.test(n))return'terminal';if(/file|read|write|edit|patch/.test(n))return'file';return'tool'}
