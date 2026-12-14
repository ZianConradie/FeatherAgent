export type Axis='horizontal'|'vertical';
export type PaneKind='chat'|'todo'|'terminal'|'file'|'tool';
export type Pane={id:string;kind:PaneKind;title:string;content:string;status:'running'|'complete'|'failed';protected?:boolean;pinned?:boolean;finishedAt?:number;expiresAt?:number};
export type LayoutNode={kind:'leaf';id:string}|{kind:'split';axis:Axis;ratio:number;first:LayoutNode;second:LayoutNode};
export const MAX_VISIBLE=8,RETENTION_MS=300_000;
export function leaves(n:LayoutNode):string[]{return n.kind==='leaf'?[n.id]:[...leaves(n.first),...leaves(n.second)]}
export function splitLargest(root:LayoutNode,id:string,axis:Axis='horizontal'):LayoutNode{
 const ids=leaves(root);if(ids.includes(id))return root;
 const rects=layoutRects(root,1200,700);
 const tools=ids.filter(k=>k!=='todo'&&k!=='chat');
 const candidates=tools.length?tools:ids.filter(k=>k!=='todo');
 const target=candidates.reduce((best,k)=>area(rects[k])>area(rects[best])?k:best,candidates[0]||ids[0]);
 function add(n:LayoutNode):LayoutNode{return n.kind==='leaf'?(n.id===target?{kind:'split',axis,ratio:.5,first:n,second:{kind:'leaf',id}}:n):{...n,first:add(n.first),second:add(n.second)}}return add(root)
}
export function rearrange(root:LayoutNode,id:string,direction:-1|1):LayoutNode{
 const ids=leaves(root),i=ids.indexOf(id),j=i+direction;if(i<0||j<0||j>=ids.length)return root;
 [ids[i],ids[j]]=[ids[j],ids[i]];
 // Exchange leaf identities in-place in the tree so split geometry itself follows the reordered panes.
 const old=leaves(root);const values=new Map(old.map((x,k)=>[x,ids[k]]));
 function swap(n:LayoutNode):LayoutNode{return n.kind==='leaf'?{kind:'leaf',id:values.get(n.id)||n.id}:{...n,first:swap(n.first),second:swap(n.second)}}
 return swap(root)
}
export function splitBounds(root:LayoutNode,id:string,width:number,height:number){
 let found:{node:Extract<LayoutNode,{kind:'split'}>;x:number;y:number;width:number;height:number}|undefined;
 function walk(n:LayoutNode,x:number,y:number,w:number,h:number):boolean{if(n.kind==='leaf')return n.id===id;let f=Math.max(.08,Math.min(.92,n.ratio));let fw=n.axis==='horizontal'?w*f:w,fh=n.axis==='vertical'?h*f:h,sx=n.axis==='horizontal'?x+fw:x,sy=n.axis==='vertical'?y+fh:y;let a=walk(n.first,x,y,fw,fh),b=walk(n.second,sx,sy,n.axis==='horizontal'?w-fw:w,n.axis==='vertical'?h-fh:h);if(a||b){found={node:n,x,y,width:w,height:h};return true}return false}
 walk(root,0,0,width,height);return found
}
function area(r:{width:number;height:number}){return r.width*r.height}
export function layoutRects(root:LayoutNode,width:number,height:number){const out:Record<string,{x:number;y:number;width:number;height:number}>={};function go(n:LayoutNode,x:number,y:number,w:number,h:number){if(n.kind==='leaf'){out[n.id]={x,y,width:w,height:h};return}const f=Math.max(.08,Math.min(.92,n.ratio));if(n.axis==='horizontal'){go(n.first,x,y,w*f,h);go(n.second,x+w*f,y,w*(1-f),h)}else{go(n.first,x,y,w,h*f);go(n.second,x,y+h*f,w,h*(1-f))}}go(root,0,0,width,height);return out}
export class Workspace {
 panes:Pane[]=[{id:'chat',kind:'chat',title:'Conversation',content:'',status:'running',protected:true},{id:'todo',kind:'todo',title:'Todo',content:'',status:'complete',protected:true,pinned:true}];root:LayoutNode={kind:'split',axis:'horizontal',ratio:.75,first:{kind:'leaf',id:'chat'},second:{kind:'leaf',id:'todo'}};queue:Pane[]=[];max=MAX_VISIBLE;
 add(p:Pane,axis:Axis='horizontal'){this.expire();const existing=this.findPane(p.id);if(existing){Object.assign(existing,p);return}if(this.panes.length>=this.max){const i=this.panes.findIndex(x=>x.id!=='chat'&&x.id!=='todo'&&!x.protected&&!x.pinned&&x.status!=='running');if(i<0){this.queue.push(p);return}this.remove(this.panes[i].id)}this.panes.push(p);this.root=splitLargest(this.root,p.id,axis)}
 findPane(id:string){return this.panes.find(x=>x.id===id)||this.queue.find(x=>x.id===id)}
 update(id:string,patch:Partial<Pane>){const p=this.findPane(id);if(p)Object.assign(p,patch);return p}
 finish(id:string,failed=false,now=Date.now()){const p=this.findPane(id);if(!p)return;p.status=failed?'failed':'complete';p.finishedAt=now;p.expiresAt=now+RETENTION_MS;this.drain()}
 expire(now=Date.now()){for(const p of [...this.panes])if(p.expiresAt&&p.expiresAt<=now&&!p.protected&&!p.pinned)this.remove(p.id);this.drain()}
 pin(id:string,value=true){const p=this.findPane(id);if(p)p.pinned=value}
 remove(id:string){if(id==='chat'||id==='todo')return;this.panes=this.panes.filter(p=>p.id!==id);this.root=prune(this.root,id)}
 reorder(ids:string[]){const order=new Map(ids.map((id,i)=>[id,i]));this.panes=[...this.panes].sort((a,b)=>(order.get(a.id)??999)-(order.get(b.id)??999))}
 move(id:string,direction:-1|1){this.root=rearrange(this.root,id,direction);this.panes=[...this.panes].sort((a,b)=>leaves(this.root).indexOf(a.id)-leaves(this.root).indexOf(b.id))}
 clearTools(){for(const p of [...this.panes])if(['terminal','file','tool'].includes(p.kind)&&p.status!=='running'&&!p.protected&&!p.pinned)this.remove(p.id);this.drain()}
 private drain(){
  while(this.queue.length){
   if(this.panes.length>=this.max){
    const i=this.panes.findIndex(x=>x.id!=='chat'&&x.id!=='todo'&&!x.protected&&!x.pinned&&x.status!=='running');
    if(i<0)return;
    this.remove(this.panes[i].id);
   }
   const p=this.queue.shift()!;
   this.panes.push(p);
   this.root=splitLargest(this.root,p.id);
  }
 }
}
function prune(n:LayoutNode,id:string):LayoutNode{if(n.kind==='leaf')return n;if(n.first.kind==='leaf'&&n.first.id===id)return n.second;if(n.second.kind==='leaf'&&n.second.id===id)return n.first;return{...n,first:prune(n.first,id),second:prune(n.second,id)}}
export function toolKind(name:string):PaneKind{const n=name.toLowerCase();if(/terminal|shell|command|process|exec/.test(n))return'terminal';if(/file|read|write|edit|patch/.test(n))return'file';if(/todo|task/.test(n))return'todo';return'tool'}
