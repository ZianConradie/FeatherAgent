import {describe,it,expect} from 'vitest';
import {Workspace,leaves,layoutRects,splitLargest,splitBounds,layoutHandles,splitHandleBounds,RETENTION_MS} from './workspace';
const pane=(id:string,status:'running'|'complete'|'failed'|'cancelled'='complete')=>({id,kind:'tool' as const,title:id,content:'',status});
describe('workspace lifecycle',()=>{
 it('keeps personal terminals protected, counts them toward limit, and preserves them on clear',()=>{const w=new Workspace();w.max=3;w.add({...pane('shell','running'),kind:'personal-terminal',protected:true,pinned:true});w.add(pane('tool'));w.add(pane('later'));expect(w.panes).toHaveLength(3);expect(w.findPane('shell')).toBeTruthy();w.clearTools();expect(w.panes.map(p=>p.id)).toContain('shell');expect(w.findPane('shell')?.kind).toBe('personal-terminal');});
 it('starts with fullscreen chat and no empty todo pane',()=>{
  const w=new Workspace();
  expect(leaves(w.root)).toEqual(['chat']);
  expect(w.panes).toHaveLength(1);
  expect(layoutRects(w.root,1000,600).chat.width).toBe(1000);
 });

 it('adds and removes todo without removing active tools',()=>{
  const w=new Workspace();
  w.add(pane('active','running'));
  w.setTodo('tasks',true);
  expect(w.panes).toHaveLength(3);
  expect(w.findPane('todo')?.protected).toBe(true);
  expect(w.findPane('active')?.status).toBe('running');

  w.setTodo('',false);
  expect(w.findPane('todo')).toBeUndefined();
  expect(leaves(w.root)).toEqual(['chat','active']);
 });

 it('queues todo with priority when active tools occupy capacity',()=>{
  const w=new Workspace();
  w.max=3;
  w.add(pane('a','running'));
  w.add(pane('b','running'));
  w.add(pane('ordinary','running'));
  w.setTodo('tasks',true);

  expect(w.panes).toHaveLength(3);
  expect(w.queue.map(p=>p.id)).toEqual(['todo','ordinary']);

  w.finish('a');
  expect(w.panes).toHaveLength(3);
  expect(w.panes.some(p=>p.id==='todo')).toBe(true);
  expect(w.findPane('b')?.status).toBe('running');
 });

 it('splits largest eligible pane deterministically and computes both split axes',()=>{const root=splitLargest({kind:'split',axis:'horizontal',ratio:.7,first:{kind:'leaf',id:'a'},second:{kind:'leaf',id:'b'}},'c','vertical');expect(leaves(root)).toEqual(['a','c','b']);const r=layoutRects(root,1000,800);expect(r.a.width).toBe(700);expect(r.c.height).toBe(400);expect(r.b.x).toBe(700)});
 it('enforces capacity, applies queued updates and completion, then replaces immediately',()=>{const w=new Workspace();w.setTodo('tasks',true);w.max=3;w.add(pane('active','running'));w.add(pane('queued'));expect(w.queue.map(x=>x.id)).toEqual(['queued']);w.update('queued',{content:'queued output'});expect(w.findPane('queued')?.content).toBe('queued output');w.finish('active',false,100);expect(w.panes.some(x=>x.id==='queued')).toBe(true);expect(w.queue).toHaveLength(0)});
 it('starts retention only on finish and expires after five minutes',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add(pane('x','running'));expect(w.panes.find(x=>x.id==='x')?.expiresAt).toBeUndefined();w.finish('x',false,1000);expect(w.panes.find(x=>x.id==='x')?.expiresAt).toBe(1000+RETENTION_MS);w.expire(1000+RETENTION_MS);expect(w.panes.some(x=>x.id==='x')).toBe(false)});
 it('preserves queued output and avoids duplicate queue capacity for the same tool identity',()=>{const w=new Workspace();w.setTodo('tasks',true);w.max=2;w.add(pane('queued','running'));w.update('queued',{content:'live output'});w.add({...pane('queued','complete'),content:'final'});expect(w.queue).toHaveLength(1);expect(w.findPane('queued')?.content).toBe('final')});
 it('does not clear running, pinned, or protected panes',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add({...pane('running','running'),kind:'terminal'});w.add({...pane('pinned'),kind:'file',pinned:true});w.add({...pane('done'),kind:'terminal'});w.clearTools();expect(w.panes.map(x=>x.id)).toEqual(['chat','todo','running','pinned'])});
 it('reorders the actual tree and reports owning split bounds',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add(pane('a'));w.add(pane('b'));const before=leaves(w.root);w.move('a',1);expect(leaves(w.root)).not.toEqual(before);expect(w.panes.map(x=>x.id)).toEqual(leaves(w.root));const b=splitBounds(w.root,'a',800,600)!;expect(b.width).toBeGreaterThan(0);expect(b.height).toBe(600)});

 it('places tools beside chat and below todo',()=>{
  const w=new Workspace();w.setTodo('tasks',true);
  w.setViewport(1000,600);
  w.add(pane('a'));
  const r=layoutRects(w.root,1000,600);
  expect(r.chat.width).toBeCloseTo(600);
  expect(r.todo.height).toBeCloseTo(150);
  expect(r.a.y).toBeCloseTo(150);
  expect(r.a.width).toBeCloseTo(400);
 });
 it('chooses the split axis using actual viewport dimensions',()=>{
  const narrow=new Workspace();narrow.setTodo('tasks',true);
  narrow.setViewport(1000,600);
  narrow.add(pane('a'));
  narrow.add(pane('b'));
  const n=layoutRects(narrow.root,1000,600);
  expect(n.a.x).toBe(n.b.x);
  expect(n.a.y).toBeLessThan(n.b.y);

  const wide=new Workspace();wide.setTodo('tasks',true);
  wide.setViewport(1800,600);
  wide.add(pane('a'));
  wide.add(pane('b'));
  const r=layoutRects(wide.root,1800,600);
  expect(r.a.y).toBe(r.b.y);
  expect(r.a.x).toBeLessThan(r.b.x);
 });
 it('maintains chat priority when splitting new tool panes',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add(pane('a'));w.add(pane('b'));const r=layoutRects(w.root,1000,600);expect(r.chat.width).toBeGreaterThan(r.todo.width);expect(r.chat.width).toBeGreaterThan(r.a.width)});
 it('reorders panes and keeps persistent panes protected',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add(pane('a'));w.remove('chat');expect(w.panes.some(x=>x.id==='chat')).toBe(true)});
 it('caps visible panes at eight and preserves running and protected panes',()=>{const w=new Workspace();w.setTodo('tasks',true);for(let i=0;i<20;i++)w.add(pane('p'+i,i<6?'running':'complete'));expect(w.panes).toHaveLength(8);expect(w.findPane('chat')?.protected).toBe(true);expect(w.findPane('todo')?.protected).toBe(true);for(let i=0;i<6;i++)expect(w.findPane('p'+i)?.status).toBe('running');});
 it('does not duplicate todo visibility or create a todo tool pane',()=>{const w=new Workspace();w.setTodo('one',true);w.setTodo('two',true);expect(w.panes.filter(p=>p.id==='todo')).toHaveLength(1);expect(w.findPane('todo')?.content).toBe('two');});
 it('keeps newly split leaves above practical minimum dimensions in a normal viewport',()=>{const w=new Workspace();w.setViewport(1200,800);for(let i=0;i<7;i++)w.add(pane('x'+i));const rects=layoutRects(w.root,1200,800);for(const id of leaves(w.root)){expect(rects[id].width).toBeGreaterThanOrEqual(120);expect(rects[id].height).toBeGreaterThanOrEqual(90)} });

 it('clamps split ratios to minimum pane extents on each axis',()=>{const horizontal={kind:'split' as const,axis:'horizontal' as const,ratio:.01,first:{kind:'leaf' as const,id:'left'},second:{kind:'leaf' as const,id:'right'}};const h=layoutRects(horizontal,800,500);expect(h.left.width).toBeGreaterThanOrEqual(160);expect(h.right.width).toBeGreaterThanOrEqual(160);const vertical={kind:'split' as const,axis:'vertical' as const,ratio:.99,first:{kind:'leaf' as const,id:'top'},second:{kind:'leaf' as const,id:'bottom'}};const v=layoutRects(vertical,800,500);expect(v.top.height).toBeGreaterThanOrEqual(120);expect(v.bottom.height).toBeGreaterThanOrEqual(120)});
 it('recalculates all remaining rectangles immediately when a pane closes',()=>{const w=new Workspace();w.setViewport(1000,600);w.add(pane('a'));w.add({...pane('shell','running'),kind:'personal-terminal',protected:true});const before=layoutRects(w.root,1000,600);w.remove('shell');const after=layoutRects(w.root,1000,600);expect(leaves(w.root)).toEqual(['chat','a']);expect(after.chat.width+after.a.width).toBeCloseTo(1000);expect(after.chat.width).toBeGreaterThan(0);expect(after.a.width).toBeGreaterThan(0);expect(Object.keys(after)).not.toContain('shell');expect(before.chat.width).toBeLessThan(1000)});

 it('tracks draggable horizontal and vertical split geometry over large moves both ways',()=>{const root={kind:'split' as const,axis:'horizontal' as const,ratio:.5,first:{kind:'leaf' as const,id:'left'},second:{kind:'split' as const,axis:'vertical' as const,ratio:.5,first:{kind:'leaf' as const,id:'top'},second:{kind:'leaf' as const,id:'bottom'}}};let handles=layoutHandles(root,1000,800);expect(handles).toHaveLength(2);const horizontal=handles.find(h=>h.axis==='horizontal')!;const vertical=handles.find(h=>h.axis==='vertical')!;expect(horizontal.x+5).toBe(500);expect(vertical.y+5).toBe(400);root.ratio=.8;root.second.ratio=.75;handles=layoutHandles(root,1000,800);const rects=layoutRects(root,1000,800);expect(rects.left.width).toBe(800);expect(handles.find(h=>h.axis==='horizontal')!.x+5).toBe(rects.left.width);expect(rects.top.height).toBe(600);expect(handles.find(h=>h.axis==='vertical')!.y+5).toBe(rects.top.height);root.ratio=.2;root.second.ratio=.25;handles=layoutHandles(root,1000,800);const back=layoutRects(root,1000,800);expect(back.left.width).toBe(200);expect(handles.find(h=>h.axis==='horizontal')!.x+5).toBe(back.left.width);expect(back.top.height).toBe(200);expect(handles.find(h=>h.axis==='vertical')!.y+5).toBe(back.top.height)});

 it('resizes only the selected nested vertical split while preserving its horizontal parent',()=>{const root={kind:'split' as const,axis:'horizontal' as const,ratio:.6,first:{kind:'leaf' as const,id:'left'},second:{kind:'split' as const,axis:'vertical' as const,ratio:.5,first:{kind:'leaf' as const,id:'top'},second:{kind:'leaf' as const,id:'bottom'}}};const parent=root.ratio;const selected=splitHandleBounds(root,'root/1',1000,800)!;expect(selected.node).toBe(root.second);const origin=selected.y;const startSplit=origin+selected.height*selected.node.ratio;const pointerStart=startSplit;const pointerEnd=pointerStart+180;const live=splitHandleBounds(root,'root/1',1000,800)!;live.node.ratio=(startSplit+(pointerEnd-pointerStart)-live.y)/live.height;const rects=layoutRects(root,1000,800);expect(root.ratio).toBe(parent);expect(root.second.ratio).toBeCloseTo(.725);expect(rects.left.width).toBe(600);expect(rects.top.height).toBe(580);expect(layoutHandles(root,1000,800).find(h=>h.id==='root/1')!.y+5).toBeCloseTo(rects.top.height)});
 it('resizes horizontal split in either direction up to its minimum pane boundaries',()=>{const root={kind:'split' as const,axis:'horizontal' as const,ratio:.5,first:{kind:'leaf' as const,id:'a'},second:{kind:'leaf' as const,id:'b'}};const bounds=splitHandleBounds(root,'root',1000,700)!;const start=500;for(const target of [820,180]){const current=splitHandleBounds(root,'root',1000,700)!;const local=Math.max(160,Math.min(840,start+(target-start)));current.node.ratio=local/current.width;const rects=layoutRects(root,1000,700);const handle=layoutHandles(root,1000,700).find(h=>h.id==='root')!;expect(handle.x+5).toBeCloseTo(rects.a.width);expect(rects.a.width).toBeCloseTo(target)}});
 it('preserves subagent panes across clearTools while clearing ordinary completed tools',()=>{const w=new Workspace();w.setTodo('tasks',true);w.add({...pane('worker'),kind:'tool',subagent:true});w.add({...pane('ordinary'),kind:'tool'});w.clearTools();expect(w.findPane('worker')).toBeTruthy();expect(w.findPane('ordinary')).toBeUndefined()});
 it('queues new output behind existing queued panes when nothing may be evicted',()=>{const w=new Workspace();w.max=3;w.setTodo('tasks',true);w.add(pane('running','running'));w.add(pane('queued'));w.add(pane('new'));expect(w.queue.map(p=>p.id)).toEqual(['queued','new']);w.finish('running');expect(w.panes.some(p=>p.id==='new')).toBe(true);expect(w.queue).toHaveLength(0)});
 it('never evicts pinned panes to satisfy the queue',()=>{const w=new Workspace();w.max=4;w.setTodo('tasks',true);w.add({...pane('pinned'),pinned:true});w.add(pane('running','running'));w.add(pane('queued'));expect(w.panes.some(p=>p.id==='queued')).toBe(false);w.finish('running');expect(w.panes.some(p=>p.id==='queued')).toBe(true);expect(w.findPane('pinned')).toBeTruthy()});
 it('keeps chat the largest pane and preserves it on clear',()=>{const w=new Workspace();w.setViewport(1400,800);w.setTodo('tasks',true);w.add(pane('a'));w.add(pane('b'));const rects=layoutRects(w.root,1400,800);const chatArea=rects.chat.width*rects.chat.height;for(const id of ['a','b','todo'])expect(chatArea).toBeGreaterThanOrEqual(rects[id].width*rects[id].height);w.clearTools();expect(w.findPane('chat')).toBeTruthy()});
 it('renders geometry descriptors for every nested handle and aligns both axes with pane boundaries',()=>{const root={kind:'split' as const,axis:'horizontal' as const,ratio:.65,first:{kind:'leaf' as const,id:'chat'},second:{kind:'split' as const,axis:'vertical' as const,ratio:.4,first:{kind:'split' as const,axis:'horizontal' as const,ratio:.5,first:{kind:'leaf' as const,id:'a'},second:{kind:'leaf' as const,id:'b'}},second:{kind:'leaf' as const,id:'c'}}};const rects=layoutRects(root,1200,900);const handles=layoutHandles(root,1200,900);expect(handles).toHaveLength(3);for(const h of handles){expect(h.id.startsWith('root')).toBe(true);if(h.axis==='horizontal'){const boundary=h.x+5;expect(Object.values(rects).some(r=>Math.abs(r.x+r.width-boundary)<.001)).toBe(true)}else{const boundary=h.y+5;expect(Object.values(rects).some(r=>Math.abs(r.y+r.height-boundary)<.001)).toBe(true)}} expect(new Set(handles.map(h=>h.id)).size).toBe(handles.length)});

 it('promotes queued panes immediately when a visible pane is manually closed',()=>{const w=new Workspace();w.max=3;w.setTodo('tasks',true);w.add(pane('running','running'));w.add(pane('queued'));expect(w.queue.map(p=>p.id)).toEqual(['queued']);w.remove('running');expect(w.queue).toHaveLength(0);expect(w.findPane('queued')).toBeTruthy()});
 it('clears completed ordinary queued panes on a new prompt without clearing protected or subagent work',()=>{const w=new Workspace();w.max=4;w.setTodo('tasks',true);w.add(pane('run','running'));w.add({...pane('worker'),subagent:true,status:'running'});w.add(pane('olddone'));w.add(pane('oldqueued'));expect(w.queue.map(p=>p.id)).toEqual(['olddone','oldqueued']);w.clearTools();expect(w.queue).toHaveLength(0);w.finish('run');expect(w.panes.some(p=>p.id==='oldqueued')).toBe(false);expect(w.findPane('worker')).toBeTruthy();expect(w.findPane('run')).toBeTruthy()});
 it('queues a personal terminal instead of dropping it when every visible pane is running',()=>{const w=new Workspace();w.max=2;w.add({...pane('busy','running')});w.add({id:'shell',kind:'personal-terminal',title:'Terminal',content:'p',status:'running',protected:true,pinned:true});expect(w.queue.map(p=>p.id)).toContain('shell');w.finish('busy');expect(w.findPane('shell')?.kind).toBe('personal-terminal')});
 it('drains queued panes immediately when a completed pane is unpinned',()=>{const w=new Workspace();w.max=4;w.setTodo('tasks',true);w.add(pane('busy','running'));w.add({...pane('pinned'),pinned:true});w.add(pane('queued'));expect(w.queue.map(p=>p.id)).toEqual(['queued']);w.pin('pinned',false);expect(w.queue).toHaveLength(0);expect(w.findPane('queued')).toBeTruthy();expect(w.findPane('busy')?.status).toBe('running')});
 it('keeps terminal states authoritative against late, duplicate and conflicting lifecycle events',()=>{
  const at=Date.now();const w=new Workspace();w.add(pane('run','running'));w.finish('run',false,at);
  expect(w.findPane('run')?.finishedAt).toBe(at);
  expect(w.findPane('run')?.expiresAt).toBe(at+RETENTION_MS);
  w.add({...pane('run','running'),content:'late running'});
  w.add({...pane('run','complete'),content:'late complete'});
  w.add({...pane('run','failed'),content:'conflicting failure'});
  w.update('run',{content:'late output',status:'failed'});
  w.finish('run',true,2000);
  expect(w.findPane('run')?.status).toBe('complete');
  expect(w.findPane('run')?.content).toBe('');
  expect(w.findPane('run')?.finishedAt).toBe(at);
  expect(w.findPane('run')?.expiresAt).toBe(at+RETENTION_MS);
  expect(w.findPane('run')?.status).not.toBe('running');
 });
 it('records failed and cancelled finishes with retention only after completion',()=>{
  const w=new Workspace();w.add(pane('failed','running'));w.add(pane('cancelled','running'));w.add(pane('long','running'));
  expect(w.findPane('long')?.expiresAt).toBeUndefined();
  w.finish('failed',true,1000);
  w.cancel('cancelled',2000);
  expect(w.findPane('failed')?.status).toBe('failed');
  expect(w.findPane('cancelled')?.status).toBe('cancelled');
  expect(w.findPane('failed')?.expiresAt).toBe(1000+RETENTION_MS);
  expect(w.findPane('cancelled')?.expiresAt).toBe(2000+RETENTION_MS);
  expect(w.findPane('long')?.status).toBe('running');
  expect(w.findPane('long')?.expiresAt).toBeUndefined();
  w.expire(2000+RETENTION_MS-1);
  expect(w.findPane('failed')).toBeUndefined();
  expect(w.findPane('cancelled')).toBeTruthy();
  expect(w.findPane('long')).toBeTruthy();
  w.expire(2000+RETENTION_MS);
  expect(w.findPane('cancelled')).toBeUndefined();
  expect(w.findPane('long')?.status).toBe('running');
 });
 it('settles running visible and queued work for turn terminal events while preserving protected and subagent panes',()=>{
  const w=new Workspace();w.max=5;w.setTodo('tasks',true);
  w.add(pane('visible','running'));w.add({...pane('worker','running'),subagent:true});w.add(pane('queued','running'));
  w.settleRunning('cancelled',5000);
  expect(w.findPane('visible')?.status).toBe('cancelled');
  expect(w.findPane('queued')?.status).toBe('cancelled');
  expect(w.findPane('queued')?.expiresAt).toBe(5000+RETENTION_MS);
  expect(w.findPane('worker')?.status).toBe('running');
  expect(w.findPane('todo')?.status).toBe('complete');
 });
 it('expires queued terminal panes without disturbing genuinely running queued work',()=>{
  const w=new Workspace();w.max=2;w.setTodo('tasks',true);w.add(pane('done','running'));
  w.finish('done',false,1000);
  w.add({...pane('queued-finished'),expiresAt:2000});
  w.add({...pane('queued-running','running')});
  w.expire(3000);
  expect(w.findPane('queued-finished')).toBeUndefined();
  expect(w.findPane('queued-running')?.status).toBe('running');
 });
 it('tombstones removed, cleared and expired panes so delayed events cannot recreate them',()=>{
  const w=new Workspace();w.max=4;
  w.add(pane('removed','running'));w.remove('removed');
  expect(w.isRetired('removed')).toBe(true);
  w.add(pane('removed','running'));
  expect(w.findPane('removed')).toBeUndefined();
  w.add(pane('cleared','running'));w.finish('cleared',false,1000);w.clearTools();
  expect(w.isRetired('cleared')).toBe(true);
  w.add({...pane('cleared'),status:'complete'});
  expect(w.findPane('cleared')).toBeUndefined();
  w.add(pane('expired','running'));w.finish('expired',false,1000);w.expire(1000+RETENTION_MS);
  expect(w.isRetired('expired')).toBe(true);
  w.add({...pane('expired'),status:'complete'});
  expect(w.findPane('expired')).toBeUndefined();
 });
 it('expires queued panes and prevents delayed resurrection',()=>{
  const w=new Workspace();w.max=2;w.add(pane('busy','running'));w.add(pane('queued','running'));
  expect(w.queue.map(p=>p.id)).toEqual(['queued']);
  w.finish('queued',false,1000);w.expire(1000+RETENTION_MS);
  expect(w.findPane('queued')).toBeUndefined();
  w.add(pane('queued','running'));
  expect(w.findPane('queued')).toBeUndefined();
 });
 it('removes a queued pane without promoting it or allowing resurrection',()=>{
  const w=new Workspace();w.max=2;w.add(pane('busy','running'));w.add(pane('queued','running'));
  expect(w.queue.map(p=>p.id)).toEqual(['queued']);
  w.remove('queued');
  expect(w.findPane('queued')).toBeUndefined();
  w.add(pane('queued','running'));
  expect(w.findPane('queued')).toBeUndefined();
  w.finish('busy',false,1000);w.expire(1000+RETENTION_MS);
  expect(w.findPane('queued')).toBeUndefined();
 });

});
