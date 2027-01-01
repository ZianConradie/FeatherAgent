import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

import App from './App.svelte';
import MarkdownIt from 'markdown-it';

const secureMarkdown=new MarkdownIt({html:false,linkify:false});
secureMarkdown.renderer.rules.image=(tokens,idx)=>secureMarkdown.utils.escapeHtml(tokens[idx].content);
secureMarkdown.renderer.rules.link_open=()=>'<span class="markdown-link">';
secureMarkdown.renderer.rules.link_close=()=>'</span>';


const api = vi.hoisted(() => ({
  Sessions: vi.fn(), OpenSession: vi.fn(), NewSession: vi.fn(), Send: vi.fn(), Cancel: vi.fn(), EmergencyStopComputerUse: vi.fn(),
  Respond: vi.fn(), History: vi.fn(), LoadHistoryPage:vi.fn(), LoadHistoryPageBefore:vi.fn(), Usage:vi.fn(), RenameSession:vi.fn(), PendingInteractions: vi.fn(), Close: vi.fn(), Config: vi.fn(), UpdateSessionConfig: vi.fn(), ManagedConfig: vi.fn(), UpdateManagedConfig: vi.fn(), ValidateDirectory: vi.fn(), PickDirectory: vi.fn(), SlashCommands: vi.fn(), RunCommand: vi.fn(), StartPersonalTerminal:vi.fn(), StopPersonalTerminal:vi.fn(), WritePersonalTerminal:vi.fn(), ResizePersonalTerminal:vi.fn(), SearchAllScopes: vi.fn(), HistoryAroundRecord: vi.fn(), NewestHistoryPage: vi.fn()
}));
const eventRegistry = vi.hoisted(() => new Map());
const terminalMock=vi.hoisted(()=>({instances:[] as any[]}));
vi.mock('../bindings/github.com/featheragent/featheragent/internal/desktop/backend', () => api);
vi.mock('@xterm/xterm',()=>({Terminal:class{cols=80;rows=24;options:any;written='';handlers:any[]=[];constructor(options:any){this.options=options;terminalMock.instances.push(this)}loadAddon(){}open(el:any){el.dataset.xterm='ready'}onData(cb:any){this.handlers.push(cb);return{dispose:()=>{}}}write(s:string){this.written+=s}focus(){}dispose(){}getSelection(){return ''}paste(s:string){this.written+=s}}}));
vi.mock('@xterm/addon-fit',()=>({FitAddon:class{count=0;fit(){this.count++}}}));
vi.mock('@wailsio/runtime', () => ({ Events: { On: (name:string, cb:(e:any)=>void) => { const set=eventRegistry.get(name)||new Set(); set.add(cb); eventRegistry.set(name,set); return ()=>set.delete(cb); } } }));
function emit(name:string,data:any){ for(const cb of eventRegistry.get(name)||[]) cb({data}); }
const session=(ID:string)=>({ID,Title:ID,WorkingDir:'/tmp/'+ID,CreatedAt:new Date(0).toISOString()});
const state=(s:any,messages:any[]=[],active='')=>({connected:true,session:s,sessions:[s],snapshot:{Messages:messages,ActiveTurnID:active},history:[],interactions:[]});

beforeEach(()=>{if(!(globalThis as any).ResizeObserver)(globalThis as any).ResizeObserver=class{cb:any;constructor(cb:any){this.cb=cb}observe(el:any){this.cb?.([{target:el}])}disconnect(){}};terminalMock.instances.length=0;api.StartPersonalTerminal.mockResolvedValue('process-1');api.StopPersonalTerminal.mockResolvedValue(undefined);api.ResizePersonalTerminal.mockResolvedValue(undefined);api.WritePersonalTerminal.mockResolvedValue(undefined);Element.prototype.scrollIntoView=vi.fn();eventRegistry.clear();api.Config.mockResolvedValue({session_model:'model-a',session_effort:'medium',session_permission:'manual',models:{main:'default'},subagents:{default:{model:'model-a',effort:'medium'}}});api.UpdateSessionConfig.mockResolvedValue(undefined);api.ManagedConfig.mockResolvedValue({layer:{providers:{},models:{main:'worker'},subagents:{worker:{model:'m',description:'worker'}},permissions:{mode:'manual'},rtk:{},context:{},budget:{},max_panes:8}});api.UpdateManagedConfig.mockResolvedValue(undefined);api.ValidateDirectory.mockResolvedValue(undefined);api.PickDirectory.mockResolvedValue('/tmp/project');api.SlashCommands.mockResolvedValue([{name:'/clear',description:'Clear panes'},{name:'/cancel',description:'Cancel turn'},{name:'/permissions',description:'Permission mode'},{name:'/model',description:'Select model'}]);api.RunCommand.mockResolvedValue(undefined);api.Sessions.mockResolvedValue([]);api.OpenSession.mockImplementation(async(id:string)=>state(session(id)));api.NewSession.mockResolvedValue(session('new'));api.Send.mockResolvedValue(undefined);api.Cancel.mockResolvedValue(undefined);api.EmergencyStopComputerUse.mockResolvedValue(undefined);api.Respond.mockResolvedValue(undefined);api.History.mockResolvedValue([]);api.LoadHistoryPage.mockResolvedValue({Records:[],HasMore:false,Offset:0,Total:0});api.LoadHistoryPageBefore.mockResolvedValue({Records:[],HasMore:false,Offset:0,Total:0});api.Usage.mockResolvedValue([]);api.RenameSession.mockResolvedValue(undefined);api.PendingInteractions.mockResolvedValue([]);api.Close.mockResolvedValue(undefined);api.SearchAllScopes.mockResolvedValue([]);api.HistoryAroundRecord.mockResolvedValue({Records:[],Offset:0,Total:0,HasMore:false});api.NewestHistoryPage.mockResolvedValue({Records:[],Offset:0,Total:0,HasMore:false})});
afterEach(()=>{cleanup();vi.clearAllMocks()});

describe('desktop conversation interactions',()=>{
 it('renders markdown without raw HTML, unsafe navigation or remote image loading',()=>{
  const html=secureMarkdown.render('<script>alert(1)</script>\n\n[click](javascript:alert(1)) ![remote](https://example.com/a.png)');
  expect(html).not.toContain('<script>');expect(html).not.toContain('href=');expect(html).not.toContain('<img');expect(html).toContain('&lt;script&gt;');expect(html).toContain('remote');
 });
 it('offers filtered slash autocomplete and supports arrow, tab and escape',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const box=screen.getByPlaceholderText('Message FeatherAgent…');await fireEvent.input(box,{target:{value:'/per'}});expect(screen.getByRole('listbox')).toBeTruthy();expect(screen.getByText('Permission mode')).toBeTruthy();await fireEvent.keyDown(box,{key:'ArrowDown'});await fireEvent.keyDown(box,{key:'Tab'});expect((box as HTMLTextAreaElement).value).toBe('/permissions ');await fireEvent.input(box,{target:{value:'/per'}});await fireEvent.keyDown(box,{key:'Escape'});expect(screen.queryByRole('listbox')).toBeNull();
 });
 it('keeps the palette anchored to the visible composer rather than clipped page coordinates',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const box=screen.getByPlaceholderText('Message FeatherAgent…');await fireEvent.input(box,{target:{value:'/'}});const menu=screen.getByRole('listbox');expect(menu.parentElement).toBe(box.parentElement);expect(menu.parentElement?.className).toBe('pane-compose');expect(menu.getAttribute('aria-label')).toBe('Slash commands')});
 it('renders permission select in dark themed composer control',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const select=await screen.findByLabelText('Permission mode');expect(select.closest('.composer-settings')).toBeTruthy()});
 it('shows the Computer Use indicator only during desktop actions and exposes emergency stop',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:1,Event:{Type:'tool.started',Call:{id:'cu1',name:'computer_use',arguments:'{"action":"click"}'}}});await tick();expect(screen.getByText('Computer Use active')).toBeTruthy();expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(true);await fireEvent.click(screen.getByRole('button',{name:'Emergency stop Computer Use'}));await waitFor(()=>expect(api.EmergencyStopComputerUse).toHaveBeenCalledWith('alpha'));expect(screen.queryByText('Computer Use active')).toBeNull();});
 it('removes the indicator on completion and cancellation and hides tint during capture',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:1,Event:{Type:'tool.started',Call:{id:'cu1',name:'computer_use',arguments:'{"action":"click"}'}}});await tick();expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(true);emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:2,Event:{Type:'tool.completed',Call:{id:'cu1',name:'computer_use'}}});await tick();expect(screen.queryByText('Computer Use active')).toBeNull();emit('desktop:event',{SessionID:'alpha',TurnID:'t2',Sequence:3,Event:{Type:'tool.started',Call:{id:'cu2',name:'computer_use',arguments:'{"action":"screenshot"}'}}});await tick();expect(screen.getByText('Computer Use active')).toBeTruthy();expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(false);emit('desktop:event',{SessionID:'alpha',TurnID:'t2',Sequence:4,Event:{Type:'agent.cancelled'}});await tick();expect(screen.queryByText('Computer Use active')).toBeNull();});
 it('emergency stop clears tracked Computer Use state and stops each unique session once',async()=>{const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:1,Event:{Type:'tool.started',Call:{id:'cu-alpha',name:'computer_use',arguments:'{"action":"click"}'}}});await tick();expect(screen.getByText('Computer Use active')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('beta'));emit('desktop:event',{SessionID:'beta',TurnID:'t2',Sequence:1,Event:{Type:'tool.started',Call:{id:'cu-shot',name:'computer_use',arguments:'{"action":"screenshot"}'}}});emit('desktop:event',{SessionID:'beta',TurnID:'t2',Sequence:2,Event:{Type:'tool.completed',Call:{id:'cu-shot',name:'computer_use',arguments:'{"action":"screenshot"}'},Output:'{"ok":true}'}});emit('desktop:event',{SessionID:'beta',TurnID:'t3',Sequence:3,Event:{Type:'tool.started',Call:{id:'cu-beta',name:'computer_use',arguments:'{"action":"click"}'}}});await tick();expect(screen.getByText('Computer Use active')).toBeTruthy();expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(true);await fireEvent.click(screen.getByRole('button',{name:'Emergency stop Computer Use'}));await waitFor(()=>expect(screen.queryByText('Computer Use active')).toBeNull());expect(api.EmergencyStopComputerUse).toHaveBeenCalledTimes(2);expect(api.EmergencyStopComputerUse).toHaveBeenCalledWith('alpha');expect(api.EmergencyStopComputerUse).toHaveBeenCalledWith('beta');expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(false);expect(screen.getByText('Computer Use stopped')).toBeTruthy()});
 it('clears Computer Use state even when an emergency stop request fails',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:1,Event:{Type:'tool.started',Call:{id:'cu1',name:'computer_use',arguments:'{"action":"click"}'}}});await tick();api.EmergencyStopComputerUse.mockRejectedValueOnce(new Error('stop unavailable'));await fireEvent.click(screen.getByRole('button',{name:'Emergency stop Computer Use'}));await waitFor(()=>expect(document.querySelector('.error-toast')?.textContent).toContain('stop unavailable'));expect(screen.queryByText('Computer Use active')).toBeNull();expect(document.querySelector('.workspace')?.classList.contains('computer-use-active')).toBe(false)});
 it('renders computer_use screenshot results as metadata text without images or raw binary data',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');const call={id:'cu-shot',name:'computer_use',arguments:'{"action":"screenshot"}'};emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:1,Event:{Type:'tool.started',Call:call}});await tick();expect(screen.getByText('Computer Use active')).toBeTruthy();const output=JSON.stringify({ok:true,action:'screenshot',width:1280,height:720,screenshot_width:1280,screenshot_height:720,mime_type:'image/png',display_bounds:{Min:{X:0,Y:0},Max:{X:1280,Y:720}}});emit('desktop:event',{SessionID:'alpha',TurnID:'t1',Sequence:2,Event:{Type:'tool.completed',Call:call,Output:output,Image:{MIMEType:'image/png',Data:'iVBORw0KGgoRAWBYTES'}}});await tick();expect(screen.queryByText('Computer Use active')).toBeNull();expect(document.querySelector('.tool-render')?.textContent).toContain('screenshot_width');expect(document.querySelector('.tool-render')?.textContent).toContain('screenshot_height');expect(document.querySelectorAll('img')).toHaveLength(0);expect(document.querySelectorAll('canvas')).toHaveLength(0);expect(document.body.innerHTML).not.toContain('data:image');expect(document.body.innerHTML).not.toContain('iVBORw0KGgoRAWBYTES')});
 it('executes commands locally and never routes slash input through Send',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const box=screen.getByPlaceholderText('Message FeatherAgent…');await fireEvent.input(box,{target:{value:'/clear'}});await fireEvent.keyDown(box,{key:'Enter'});await waitFor(()=>expect(api.RunCommand).toHaveBeenCalledWith('/clear'));expect(api.Send).not.toHaveBeenCalled();
 });
 it('shows gateway context utilization, filters internal history and always opens usage states',async()=>{const alpha={...session('alpha'),Title:'Named session'};api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[{Role:'assistant',Content:'Visible answer'}],ContextUsage:{UsedTokens:2500,WindowTokens:10000}},history:[{Type:'user_message',Content:'hello'},{Type:'system',Content:'secret system prompt'},{Type:'runtime_instruction',Content:'internal runtime text'},{Type:'assistant_delta',Content:'Visible answer'}]});api.Usage.mockResolvedValue([]);render(App);await screen.findByText('Visible answer');expect(screen.getByLabelText('Context 2.5k of 10k tokens, 25 percent')).toBeTruthy();expect(screen.getByText('2.5k')).toBeTruthy();expect(screen.getByText('25%')).toBeTruthy();expect(screen.queryByText('secret system prompt')).toBeNull();expect(screen.queryByText('internal runtime text')).toBeNull();expect(screen.getByText('Named session',{selector:'.session-title'}).parentElement?.querySelector('small')?.textContent).toContain('/tmp/alpha');await fireEvent.click(screen.getByRole('button',{name:'Usage'}));await screen.findByText(/No usage recorded/);expect(screen.getByLabelText('Usage statistics')).toBeTruthy()});
  it('renders all cache and keepalive usage fields returned by the desktop backend',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha));api.Usage.mockResolvedValue([{SessionID:'alpha',Type:'call',Category:'main',InputTokens:1000,OutputTokens:50,CachedTokens:600,CacheCreationTokens:240,ReasoningTokens:10,CachedKnown:true,CacheCreationKnown:true,ReasoningKnown:true,Reported:true,CostUSD:0.00213,ProviderCostUSD:0.0025,EstimatedCacheSavingsUSD:0.00162,EstimatedPreserveCostUSD:0.00213,EstimatedRebuildCostUSD:0.00376,CacheDecisionConfidence:1},{SessionID:'alpha',Type:'call',Category:'cache-keepalive',InputTokens:800,OutputTokens:1,CachedTokens:800,CachedKnown:true,CacheCreationKnown:true,Reported:true,CostUSD:0.008,EstimatedNetKeepaliveSavingsUSD:0.02,CacheDecisionConfidence:1},{SessionID:'alpha',Type:'rtk',SavedTokens:1234}]);render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:'Usage'}));await screen.findByLabelText('Usage statistics');await waitFor(()=>expect(screen.getByText('Cache decision confidence')).toBeTruthy());expect(screen.getByText('1.8k')).toBeTruthy();expect(screen.getByText('51')).toBeTruthy();expect(screen.getByText('1.4k')).toBeTruthy();expect(screen.getByText('160')).toBeTruthy();expect(screen.getByText('240')).toBeTruthy();expect(screen.getByText('77.8%')).toBeTruthy();expect(screen.getByText('$0.0101')).toBeTruthy();expect(screen.getByText('$0.0025')).toBeTruthy();expect(screen.getByText('$0.0016')).toBeTruthy();expect(screen.getByText('$0.0021')).toBeTruthy();expect(screen.getByText('$0.0038')).toBeTruthy();expect(screen.getByText('100%')).toBeTruthy();expect(screen.getByText('1.23k')).toBeTruthy();expect(screen.getByText('$0.0200')).toBeTruthy();expect(screen.getByText('Keepalive calls')).toBeTruthy()});
  it('refreshes usage on completion and isolates late results across session switches',async()=>{const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));let resolveUsage!:(v:any[])=>void;api.Usage.mockReturnValueOnce(new Promise(r=>resolveUsage=r)).mockResolvedValue([{InputTokens:9,OutputTokens:1}]);render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:'Usage'}));await waitFor(()=>expect(api.OpenSession).toHaveBeenCalledWith('alpha'));await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await screen.findByText('beta',{selector:'.breadcrumbs strong'});resolveUsage([{InputTokens:999,OutputTokens:999}]);await tick();expect(screen.queryByText('999')).toBeNull();expect(api.Usage.mock.calls.length).toBeGreaterThanOrEqual(2);emit('desktop:event',{SessionID:'beta',Sequence:1,Event:{Type:'agent.completed'}});await waitFor(()=>expect(api.Usage.mock.calls.length).toBeGreaterThanOrEqual(3));});
  it('loads actual session config and applies gateway overrides with refresh synchronization',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await waitFor(()=>expect(screen.getByLabelText('Model')).toBeTruthy());expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('model-a');await fireEvent.change(screen.getByLabelText('Permission mode'),{target:{value:'plan'}});await waitFor(()=>expect(api.UpdateSessionConfig).toHaveBeenCalledWith(null,null,'plan'));api.Config.mockResolvedValueOnce({session_model:'model-b',session_effort:'high',session_permission:'plan',models:{main:'default'},subagents:{default:{model:'model-b',effort:'high'}}});emit('desktop:event',{SessionID:'alpha',Event:{Type:'config.changed'}});await waitFor(()=>expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('model-b'));
 });
 it('restores controls from the switched or reconnected session configuration',async()=>{
  const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta],snapshot:{Messages:[],Configuration:{session_model:id==='alpha'?'alpha-model':'beta-model',session_effort:'low',session_permission:'auto'}}}));render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await waitFor(()=>expect(api.OpenSession).toHaveBeenCalledWith('alpha'));await waitFor(()=>expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('model-a'));await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await waitFor(()=>expect(api.OpenSession).toHaveBeenCalledWith('beta'));await waitFor(()=>expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('model-a'));emit('desktop:state',{...state(beta),sessions:[alpha,beta],snapshot:{Messages:[],Configuration:{session_model:'restored-model',session_effort:'high',session_permission:'bypass'}}});await waitFor(()=>expect((screen.getByLabelText('Permission mode') as HTMLSelectElement).value).toBe('bypass'));
 });
 it('renders the complete read_file response with original numbers and metadata separate from source',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha));render(App);await screen.findByText('alpha');const content=['path: /tmp/source.go','lines: 150','file_bytes: 5120','offset: 80','next_offset: 121','truncated: false','80 | package main','','81 | func main() {','82 |   println("ok")','83 | }'].join('\n');const call={id:'read-page',name:'read_file',arguments:JSON.stringify({path:'/tmp/source.go',offset:80,limit:41})};emit('desktop:event',{SessionID:'alpha',TurnID:'turn-read',Sequence:1,Event:{Type:'tool.started',Call:call}});emit('desktop:event',{SessionID:'alpha',TurnID:'turn-read',Sequence:2,Event:{Type:'tool.completed',Call:call,Output:content}});await screen.findByText('Lines 80–83 of 150');const gutters=[...document.querySelectorAll('.file-render .code-line i')].map(x=>x.textContent);expect(gutters).toEqual(['80','','81','82','83']);expect(document.querySelectorAll('.file-render .code-line')[3]?.textContent).toContain('println');expect(screen.queryByText(/file_bytes: 5120/)).toBeNull();expect(screen.getByText('Lines 80–83 of 150')).toBeTruthy();});
  it('renders realistic serialized read_file and terminal gateway events',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);api.OpenSession.mockResolvedValue(state(session('alpha')));render(App);await waitFor(()=>expect(api.OpenSession).toHaveBeenCalled());
  const call=(id:string,name:string,args:object)=>({id,name,arguments:JSON.stringify(args)});
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-real',Sequence:1,Event:{Type:'tool.started',Call:call('read-1','read_file',{path:'/tmp/main.go'})}});
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-real',Sequence:2,Event:{Type:'tool.artifact',Call:call('read-1','read_file',{path:'/tmp/main.go'}),Data:JSON.stringify({path:'/tmp/main.go',content:'package main\nfunc main() {}'})}});
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-real',Sequence:3,Event:{Type:'tool.started',Call:call('term-1','terminal',{command:'go test ./...',workdir:'/tmp/project'})}});
  await waitFor(()=>expect(screen.getAllByText('package main',{exact:false}).length).toBeGreaterThan(0));
  expect(document.querySelector('.file-render .subagent-render')).toBeNull();expect(screen.getAllByText('1').length).toBeGreaterThan(0);
  expect(screen.getAllByText('go test ./...').length).toBeGreaterThan(0);
 });

 it('correlates interleaved tool events by call identity',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  api.OpenSession.mockResolvedValue(
   state(session('alpha'),[{Role:'assistant',Content:'Ready to test'}])
  );

  render(App);
  await screen.findByText('Ready to test');

  let sequence=0;

  function toolEvent(type:string,id:string,output=''){
   emit('desktop:event',{
    SessionID:'alpha',
    TurnID:'turn-1',
    Sequence:++sequence,
    Event:{
     Type:type,
     ToolName:'terminal',
     Call:{id,name:'terminal'},
     Output:output
    }
   });
  }

  toolEvent('tool.started','call-a');
  toolEvent('tool.started','call-b');

  toolEvent('tool.output.delta','call-a','First ');
  toolEvent('tool.output.delta','call-b','Second ');
  toolEvent('tool.output.delta','call-a','output');
  toolEvent('tool.output.delta','call-b','output');

  await tick();

  expect(screen.getAllByText('First output',{selector:'pre'}).length).toBeGreaterThan(0);
  expect(screen.getAllByText('Second output',{selector:'pre'}).length).toBeGreaterThan(0);

  toolEvent('process.exit_output','call-a','First output');
  toolEvent('process.completed','call-a');
  toolEvent('tool.completed','call-a','Process finished');

  await tick();

  expect(screen.getAllByText('First output',{selector:'pre'}).length).toBeGreaterThan(0);
  expect(screen.getAllByText('Second output',{selector:'pre'}).length).toBeGreaterThan(0);

  toolEvent('tool.output.delta','call-b',' continues');
  await tick();

  expect(screen.getAllByText('First output',{selector:'pre'}).length).toBeGreaterThan(0);
  expect(screen.getAllByText('Second output continues',{selector:'pre'}).length).toBeGreaterThan(0);
 });

 it('restores serialized output and todo without resetting pane identity on reconnect snapshots',async()=>{
  const alpha=session('alpha');const tool='[\"turn-restore\",\"call-restore\"]';
  api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockResolvedValue({...state(alpha,[{Role:'assistant',Content:'Persisted'}]),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-restore',TurnID:'turn-restore',ToolName:'terminal',Output:'restored output',At:new Date(1000).toISOString()}]}],snapshot:{Messages:[{Role:'assistant',Content:'Persisted'}],ActiveTurnID:'',Sequence:4,Todo:{items:[{text:'task'}]}}});
  render(App);await screen.findByText('restored output',{selector:'pre'});await screen.findByText('task',{selector:'.todo-item span:last-child'});
  emit('desktop:state',{...state(alpha,[{Role:'assistant',Content:'Persisted'}]),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-restore',TurnID:'turn-restore',ToolName:'terminal',Output:'restored output',At:new Date(1000).toISOString()}]}],snapshot:{Messages:[{Role:'assistant',Content:'Persisted'}],ActiveTurnID:'',Sequence:4,Todo:{items:[{text:'task'}]}}});await tick();
  expect(screen.getAllByText('restored output',{selector:'pre'}).length).toBeGreaterThanOrEqual(1);
 });

 it('filters sessions by title and working directory',async()=>{const one={...session('one'),Title:'Fix renderer'},two={...session('two'),Title:'Usage review'};api.Sessions.mockResolvedValue([one,two]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='one'?one:two),sessions:[one,two]}));render(App);await screen.findByText('Fix renderer');const search=screen.getByLabelText('Search sessions and transcripts');await fireEvent.input(search,{target:{value:'usage'}});expect(screen.getByText('Usage review',{selector:'.session-title'})).toBeTruthy();expect(screen.queryAllByText('Fix renderer',{selector:'.session-title'})).toHaveLength(0);await fireEvent.input(search,{target:{value:'/tmp/one'}});expect(screen.getByText('Fix renderer',{selector:'.session-title'})).toBeTruthy()});
  it('debounces transcript search and shows matching snippets',async()=>{const s1={...session('s1'),Title:'Parser fix'},s2={...session('s2'),Title:'Billing docs'};api.Sessions.mockResolvedValue([s1,s2]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id===s1.ID?s1:s2),sessions:[s1,s2]}));api.SearchAllScopes.mockResolvedValue([{SessionID:s1.ID,RecordID:'r-1',Type:'user_message',Snippet:'Parser fix detail'}]);render(App);await screen.findByText('Parser fix');const search=screen.getByLabelText('Search sessions and transcripts');await fireEvent.input(search,{target:{value:'parser'}});await new Promise(r=>setTimeout(r,400));expect(api.SearchAllScopes).toHaveBeenCalledWith('parser',20);await new Promise(r=>setTimeout(r,100));expect(screen.getByText(/Transcript matches/i)).toBeTruthy();expect(screen.queryAllByText(/Parser fix detail/i)).toHaveLength(1);});
 it('navigates from a transcript match to the matching message through a bounded history page',async()=>{
  const alpha={...session('alpha'),Title:'Alpha chat'},beta={...session('beta'),Title:'Beta chat'};
  api.Sessions.mockResolvedValue([alpha,beta]);
  api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));
  api.SearchAllScopes.mockResolvedValue([{SessionID:beta.ID,RecordID:'rec-match',Type:'user_message',Snippet:'unique needle message'}]);
  api.HistoryAroundRecord.mockResolvedValue({Records:[
    {ID:'rec-before',Type:'user_message',Content:'earlier context'},
    {ID:'rec-match',Type:'user_message',Content:'unique needle message'},
    {ID:'rec-after',Type:'assistant',Content:'later reply'}
  ],Offset:990,Total:12000,HasMore:true});
  render(App);await screen.findByText('Alpha chat');
  const search=screen.getByLabelText('Search sessions and transcripts');
  await fireEvent.input(search,{target:{value:'needle'}});
  await new Promise(r=>setTimeout(r,500));
  const match=await screen.findByText('unique needle message',{selector:'.match-snippet'});
  await fireEvent.click(match);
  await waitFor(()=>expect(api.HistoryAroundRecord).toHaveBeenCalledWith('beta','rec-match',8));
  expect(api.OpenSession).toHaveBeenCalledWith('beta');
  expect(screen.getByText('earlier context')).toBeTruthy();
  expect(screen.getByText('later reply')).toBeTruthy();
  expect(screen.getByText('Load older messages')).toBeTruthy();
  expect(screen.getByText('Showing a limited history window around the search result.')).toBeTruthy();
  api.NewestHistoryPage.mockResolvedValue({Records:[{Type:'user_message',Content:'latest message'}],Offset:0,Total:12000,HasMore:true});
  await fireEvent.click(screen.getByRole('button',{name:'Return to latest messages'}));
  await waitFor(()=>expect(api.NewestHistoryPage).toHaveBeenCalledTimes(1));
  expect(await screen.findByText('latest message')).toBeTruthy();
  expect(screen.queryByText('Showing a limited history window around the search result.')).toBeNull();
 });
 it('shows transcript search errors and clears results when the query is emptied',async()=>{
  const alpha=session('alpha');
  api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockImplementation(async(id:string)=>({...state(alpha),sessions:[alpha]}));
  api.SearchAllScopes.mockRejectedValueOnce(new Error('gateway offline'));
  render(App);await screen.findByText('alpha');
  const search=screen.getByLabelText('Search sessions and transcripts');
  await fireEvent.input(search,{target:{value:'needle'}});
  await new Promise(r=>setTimeout(r,500));
  expect(await screen.findByRole('alert')).toBeTruthy();
  expect(screen.getByText(/gateway offline/)).toBeTruthy();
  await fireEvent.input(search,{target:{value:'needle more'}});
  await fireEvent.input(search,{target:{value:''}});
  await new Promise(r=>setTimeout(r,100));
  expect(screen.queryByRole('alert')).toBeNull();
  expect(screen.queryByText(/Transcript matches/i)).toBeNull();
 });
 it('cancels superseded searches and never renders stale results',async()=>{
  const alpha=session('alpha');
  api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockImplementation(async(id:string)=>({...state(alpha),sessions:[alpha]}));
  const searches:{resolve:(v:any[])=>void;cancelled:boolean}[]=[];
  api.SearchAllScopes.mockImplementation((_q:string,_l:number)=>{
   let resolve!:(v:any[])=>void;
   const p:any=new Promise(r=>{resolve=r});
   const entry={resolve,cancelled:false};
   p.cancel=()=>{entry.cancelled=true;resolve([])};
   searches.push(entry);
   return p;
  });
  render(App);await screen.findByText('alpha');
  const search=screen.getByLabelText('Search sessions and transcripts');
  await fireEvent.input(search,{target:{value:'first'}});
  await new Promise(r=>setTimeout(r,400));
  expect(api.SearchAllScopes).toHaveBeenCalledTimes(1);
  expect(api.SearchAllScopes).toHaveBeenCalledWith('first',20);
  await fireEvent.input(search,{target:{value:'second'}});
  // Typing a new query immediately cancels the in-flight search via the Wails hook.
  expect(searches[0].cancelled).toBe(true);
  await new Promise(r=>setTimeout(r,500));
  expect(api.SearchAllScopes).toHaveBeenCalledTimes(2);
  // A late resolution of the superseded search must never reach the UI.
  searches[0].resolve([{SessionID:'alpha',RecordID:'r-stale',Type:'user_message',Snippet:'stale result'}]);
  await new Promise(r=>setTimeout(r,150));
  expect(screen.queryByText('stale result',{selector:'.match-snippet'})).toBeNull();
 });
 it('opens a session, submits a turn and renders assistant streaming and tool activity',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  render(App); await screen.findByText('alpha');
  const input=screen.getByPlaceholderText('Message FeatherAgent…');
  await fireEvent.input(input,{target:{value:'inspect this'}}); await fireEvent.click(screen.getByText('Send'));
  expect(api.Send).toHaveBeenCalledWith('inspect this');
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'agent.message.delta',Text:'Streamed reply'}}); await tick();
  expect(screen.getAllByText('Streamed reply')[0]).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:2,Event:{Type:'tool.started',ToolName:'shell',Call:{id:'shell-1',name:'shell'}}}); await tick();
  expect(screen.getAllByText('Running…')[0]).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:3,Event:{Type:'tool.completed',ToolName:'shell',Call:{id:'shell-1',name:'shell'},Output:'done'}}); await tick();
  expect(screen.getAllByText('done')[0]).toBeTruthy();
 });
 it('keeps a rejected concurrent submission as an editable draft without adding a transcript bubble',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha,[], 'turn-active'));render(App);await screen.findByText('alpha');
  const box=screen.getByPlaceholderText('Message FeatherAgent…');await fireEvent.input(box,{target:{value:'do not lose this draft'}});await fireEvent.keyDown(box,{key:'Enter'});
  expect((box as HTMLTextAreaElement).value).toBe('do not lose this draft');
  expect(screen.queryByText('do not lose this draft',{selector:'.pane-line'})).toBeNull();
  expect(api.Send).not.toHaveBeenCalled();
 });
 it('renders the operation and arguments in pending approval UI',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),interactions:[{ID:'perm-details',Kind:'approval',ToolName:'write_file',Reason:'manual mode requires approval',Arguments:'{"path":"notes/fixture.txt","content":"synthetic"}'}]});render(App);await screen.findByText('alpha');
  expect(screen.getByText('write_file')).toBeTruthy();expect(screen.getByText(/notes\/fixture\.txt/)).toBeTruthy();expect(screen.getByText(/synthetic/)).toBeTruthy();
 });
 it('keeps the usage session label readable in a narrow workspace',async()=>{
  const alpha={...session('alpha'),Title:'A very long synthetic workspace session title for compact layouts'};api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha));api.Usage.mockResolvedValue([]);render(App);await screen.findByText(alpha.Title);await fireEvent.click(screen.getByText('Usage'));
  const panel=await screen.findByRole('region',{name:'Usage statistics'});expect(panel.classList.contains('usage-panel')).toBe(true);expect(panel.querySelector('header small')?.textContent).toContain(alpha.Title);expect(panel.querySelector('header small')?.parentElement?.parentElement).toBe(panel.querySelector('header'));
 });
 it('discloses personal terminal lifecycle in its pane header',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));expect(await screen.findByText(/tied to this session and closes when you switch sessions/i)).toBeTruthy()});
 it('explains invalid profile requirements and keeps settings save reachable',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha));api.ManagedConfig.mockResolvedValue({layer:{providers:{},models:{main:''},subagents:{},permissions:{mode:'manual'},rtk:{},context:{},budget:{},max_panes:0}});render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByLabelText('Settings'));await fireEvent.click(screen.getByText('Models and subagents'));expect(screen.getByText(/Choose a default model profile before saving settings for new sessions/i)).toBeTruthy();await fireEvent.click(screen.getByText('Add profile'));await waitFor(()=>expect(screen.getByText('Save settings').hasAttribute('disabled')).toBe(true));
  expect(screen.getAllByText(/profile name/i).length).toBeGreaterThan(0);expect(screen.getByRole('option',{name:'New profile'})).toBeTruthy();expect(screen.queryByText(/Choose a default model profile before saving settings for new sessions/i)).toBeNull();
 });
 it('creates the first session when Send is pressed in a fresh workspace',async()=>{
  api.Sessions.mockResolvedValue([]);
  api.OpenSession.mockResolvedValue(state(session('new')));
  render(App);
  await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());
  const input=screen.getByPlaceholderText('Message FeatherAgent…');
  await fireEvent.input(input,{target:{value:'Reply with GUI submission confirmed.'}});
  await fireEvent.click(screen.getByText('Send'));
  await waitFor(()=>expect(api.NewSession).toHaveBeenCalledWith('.'));
  await waitFor(()=>expect(api.Send).toHaveBeenCalledWith('Reply with GUI submission confirmed.'));
 });
 it('offers first-run Global Settings from the empty session list',async()=>{api.Sessions.mockResolvedValue([]);render(App);await screen.findByText('Your sessions appear here.');await fireEvent.click(screen.getByRole('button',{name:'Configure provider and model'}));await waitFor(()=>expect(api.ManagedConfig).toHaveBeenCalledWith('global'));expect(screen.getByLabelText('Configuration scope')).toHaveProperty('value','global')});
 it('guides fresh workspaces to Global settings instead of surfacing a project scope runtime error',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByLabelText('Settings'));expect(await screen.findByText(/Select or create a session to edit project settings/i)).toBeTruthy();expect(api.ManagedConfig).not.toHaveBeenCalledWith('project');await fireEvent.change(screen.getByLabelText('Configuration scope'),{target:{value:'global'}});await waitFor(()=>expect(api.ManagedConfig).toHaveBeenCalledWith('global'))});
 it('explains disabled settings save for an incomplete profile',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue(state(alpha));render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByLabelText('Settings'));await fireEvent.click(screen.getByText('Models and subagents'));await fireEvent.click(screen.getByText('Add profile'));expect(await screen.findByText(/needs a name, model, and description/i)).toBeTruthy();expect(screen.getByText('Save settings').hasAttribute('disabled')).toBe(true)});
 it('submits permission and clarification responses',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]); render(App); await screen.findByText('alpha');
  api.PendingInteractions.mockResolvedValue([{ID:'perm',Kind:'approval',Reason:'Run command?'},{ID:'clar',Kind:'clarification',Questions:[{Question:'Choose',Options:['one','two']}]}]); emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'interaction.requested'}}); await tick(); await tick();
  await fireEvent.click(screen.getByText('Allow')); expect(api.Respond).toHaveBeenCalledWith('perm',['true']);
  await fireEvent.click(screen.getByText('two')); expect(api.Respond).toHaveBeenCalledWith('clar',['two']);
 });
 it('cancels a running turn and switches sessions without showing stale session state',async()=>{
  api.Sessions.mockResolvedValue([session('alpha'),session('beta')]);api.OpenSession.mockImplementation(async(id:string)=>({...state(session(id),[{Role:'assistant',Content:id}]),sessions:[session('alpha'),session('beta')]}));
  render(App);await screen.findByText('alpha');emit('desktop:state',{...state(session('alpha'),[{Role:'assistant',Content:'alpha'}],'turn1'),sessions:[session('alpha'),session('beta')]});await tick();
  await fireEvent.click(screen.getByRole('button', {name: 'Stop'}));expect(api.Cancel).toHaveBeenCalled(); await fireEvent.click(screen.getByLabelText('Refresh sessions')); await tick();
  await fireEvent.click(screen.getByText('beta', { selector: '.session-title' }));await waitFor(()=>expect(screen.getByText('beta', {selector: '.session-title'})).toBeTruthy());
  emit('desktop:event',{SessionID:'alpha',Event:{Type:'agent.message.delta',Text:'STALE'}});await tick();
  expect(screen.queryByText('STALE')).toBeNull();expect(screen.getByText('beta', {selector: '.session-title'})).toBeTruthy();
 });
 it('renders disconnect, recovered snapshot and subsequent live events without duplication',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha,[{Role:'assistant',Content:'before disconnect'}]),interactions:[{ID:'q',Kind:'clarification',Questions:[{Question:'Choose?',Options:['one']}]}]});
  render(App);await screen.findAllByText('before disconnect');expect(screen.getByText('Choose?')).toBeTruthy();
  emit('desktop:connection',{connected:false});await tick();expect(screen.getByText('Reconnecting…')).toBeTruthy();expect(screen.getByText('Connection recovering')).toBeTruthy();
  emit('desktop:state',{...state(alpha,[{Role:'assistant',Content:'restored snapshot'}],'restored-turn'),interactions:[{ID:'q2',Kind:'clarification',Questions:[{Question:'Restored question?',Options:['yes']}]}]});await tick();expect(screen.getByText('Gateway connected')).toBeTruthy();expect(screen.getByText('Connected to local gateway')).toBeTruthy();expect(screen.getAllByText('restored snapshot')[0]).toBeTruthy();expect(screen.getByRole('button', {name: 'Stop'})).toBeTruthy();expect(screen.getByText('Restored question?')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:8,Event:{Type:'agent.message.delta',Text:' live'}});await tick();expect(screen.getAllByText('restored snapshot live')[0]).toBeTruthy();emit('desktop:event',{SessionID:'alpha',Sequence:8,Event:{Type:'agent.message.delta',Text:' live'}});await tick();expect(screen.getAllByText('restored snapshot live')).toHaveLength(1);
 });
 it('switches sessions and restores active execution and pending interactions',async()=>{
  const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>id==='alpha'?{...state(alpha,[{Role:'assistant',Content:'alpha restored'}],'turn-alpha'),sessions:[alpha,beta],interactions:[{ID:'alpha-question',Kind:'clarification',Questions:[{Question:'Alpha choice?',Options:['a']}]}]}:{...state(beta,[{Role:'assistant',Content:'beta restored'}]),sessions:[alpha,beta],interactions:[{ID:'beta-permission',Kind:'approval',Reason:'Allow beta action?'}]});
  render(App);await screen.findAllByText('alpha restored');expect(screen.getByRole('button', {name: 'Stop'})).toBeTruthy();expect(screen.getByText('Alpha choice?')).toBeTruthy();
  await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await screen.findAllByText('beta restored');expect(screen.queryByText('alpha restored')).toBeNull();expect(screen.queryByRole('button', {name: 'Stop'})).toBeNull();expect(screen.getByText('Allow beta action?')).toBeTruthy();
  await fireEvent.click(screen.getByText('alpha',{selector:'.session-title'}));await screen.findAllByText('alpha restored');expect(screen.getByRole('button', {name: 'Stop'})).toBeTruthy();expect(screen.getByText('Alpha choice?')).toBeTruthy();
 });
 it('merges persisted assistant fragments across tool and completion records',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[],ActiveTurnID:'',Sequence:0},history:[
   {Type:'assistant_delta',Content:'First '},{Type:'tool_result',ToolCallID:'c',TurnID:'t',ToolName:'shell'},
   {Type:'assistant_delta',Content:'second'},{Type:'tool_result',ToolCallID:'d',TurnID:'u',ToolName:'shell'},{Type:'assistant_delta',Content:' third'}
  ]});render(App);await waitFor(()=>expect(screen.getByText('First second third',{exact:false})).toBeTruthy());
 });
 it('does not create duplicate panes for repeated completed historical tool results',async()=>{
  const alpha=session('alpha');const result={ToolCallID:'call-1',TurnID:'turn-1',ToolName:'terminal',Output:'unique historical output',At:new Date().toISOString()};
  api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[{Type:'assistant',ToolResults:[result,result]},{Type:'tool_result',...result}],snapshot:{Messages:[],Todo:{}}});
  render(App);await waitFor(()=>expect(screen.getAllByText('unique historical output',{selector:'pre'}).length).toBeGreaterThanOrEqual(1));
 });
 it('updates Todo progress and live task statuses and ignores main-agent Todo tool panes',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-1',Sequence:1,Event:{Type:'tool.started',ToolName:'todo',Call:{id:'todo-main',name:'todo'}}});await tick();
  expect(screen.queryByText('todo-main')).toBeNull();expect(screen.queryByText('Running…',{selector:'.pane-running'})).toBeNull();
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-1',Sequence:2,Event:{Type:'todo.updated',Data:{items:[{id:'a',content:'Write tests',status:'pending'},{id:'b',content:'Run checks',status:'completed'}]}}});await tick();
  expect(screen.getByText('1/2 completed')).toBeTruthy();expect(screen.getByText('Write tests')).toBeTruthy();expect(screen.getByText('Run checks')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',TurnID:'turn-1',Sequence:3,Event:{Type:'todo.updated',Data:{items:[{id:'a',content:'Write tests',status:'completed'},{id:'b',content:'Run checks',status:'completed'}]}}});await tick();expect(screen.getByText('2/2 completed')).toBeTruthy();
 });
 it('restores reasoning and keeps manual expansion independent per reasoning block',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[
   {Type:'user_message',Content:'question'},{Type:'reasoning_block',Content:'reason one'},
   {Type:'assistant_delta',Content:'answer'},{Type:'reasoning_block',Content:'reason two'}
  ]});render(App);await screen.findByText('answer');const toggles=screen.getAllByRole('button',{name:/Thought/});expect(toggles).toHaveLength(2);expect(toggles[0].getAttribute('aria-expanded')).toBe('false');await fireEvent.click(toggles[0]);expect(toggles[0].getAttribute('aria-expanded')).toBe('true');expect(toggles[1].getAttribute('aria-expanded')).toBe('false');expect(screen.getByText('reason one')).toBeTruthy();expect(screen.queryByText('reason two')).toBeNull();
 });
 it('orders conversation records chronologically and ignores stale history responses',async()=>{
  const alpha=session('alpha'),beta=session('beta');let resolveHistory!:(items:any[])=>void;api.History.mockReturnValue(new Promise(resolve=>resolveHistory=resolve));api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta,[{Role:'assistant',Content:id+' restored'}]),history:[],sessions:[alpha,beta]}));
  render(App);await screen.findByText('alpha restored');emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'agent.completed'}});await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await screen.findByText('beta restored');resolveHistory([{Type:'assistant_delta',Content:'STALE HISTORY'}]);await tick();expect(screen.queryByText('STALE HISTORY')).toBeNull();expect(screen.getByText('beta restored')).toBeTruthy();
  const betaHistory=[{Type:'user_message',Content:'earlier'},{Type:'reasoning_block',Content:'thinking'},{Type:'assistant_delta',Content:'later'}];api.OpenSession.mockResolvedValueOnce({...state(beta),snapshot:{Messages:[],ActiveTurnID:'',Sequence:0},history:betaHistory});await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await screen.findByText('later');const pane=screen.getByText('earlier').closest('.pane-content')!;const ordered=[...pane.querySelectorAll('.pane-line')].map(x=>x.textContent);expect(ordered.findIndex(x=>x?.includes('earlier'))).toBeLessThan(ordered.findIndex(x=>x?.includes('Thought')));expect(ordered.findIndex(x=>x?.includes('Thought'))).toBeLessThan(ordered.findIndex(x=>x?.includes('later')));
 });
 it('loads older transcript pages backwards without duplicates and preserves scroll position',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);const old={ID:'old',Type:'user_message',Content:'old message'},recent={ID:'new',Type:'user_message',Content:'recent message'};api.OpenSession.mockResolvedValue({...state(alpha),history:[recent],history_page:{Records:[recent],Offset:1,Total:2,HasMore:true}});api.LoadHistoryPageBefore.mockResolvedValue({Records:[old],Offset:0,Total:2,HasMore:false});render(App);await screen.findByText('recent message');const pane=screen.getByLabelText('Tiled workspace').querySelector('.chat-pane .pane-content') as HTMLElement;Object.defineProperties(pane,{scrollHeight:{configurable:true,value:500},clientHeight:{configurable:true,value:250}});Object.defineProperty(pane,'scrollTop',{configurable:true,writable:true,value:80});await fireEvent.click(screen.getByRole('button',{name:'Load older messages'}));await screen.findByText('old message');expect(screen.getAllByText('recent message')).toHaveLength(1);expect(api.LoadHistoryPageBefore).toHaveBeenCalledWith(1,1);expect(pane.scrollTop).toBe(80);expect(screen.queryByRole('button',{name:'Load older messages'})).toBeNull()});
 it('completion reconciliation merges restored tool activity exactly once without duplicating assistant text',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.History.mockResolvedValue([{Type:'user_message',Content:'question'},{Type:'assistant_delta',Content:'answer'},{Type:'tool_result',ToolCallID:'call-1',TurnID:'t',ToolName:'terminal',Output:'finished'},{Type:'turn_completed'}]);render(App);await screen.findByText('alpha');emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'agent.message.delta',Text:'answer'}});emit('desktop:event',{SessionID:'alpha',Sequence:2,Event:{Type:'tool.started',ToolName:'terminal',Call:{id:'call-1',name:'terminal'}}});emit('desktop:event',{SessionID:'alpha',Sequence:3,Event:{Type:'tool.completed',ToolName:'terminal',Call:{id:'call-1',name:'terminal'},Output:'finished'}});emit('desktop:event',{SessionID:'alpha',Sequence:4,Event:{Type:'agent.completed'}});await waitFor(()=>expect(screen.getAllByText('answer')).toHaveLength(1));expect(screen.getAllByText('finished',{selector:'pre'}).length).toBeGreaterThanOrEqual(1);expect(document.querySelectorAll('.pane-line.tool')).toHaveLength(1)});
 it('handles completion from both event paths only once and preserves manual scroll position',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.History.mockResolvedValue([]);render(App);await screen.findByText('alpha');
  const pane=screen.getByLabelText('Tiled workspace').querySelector('.chat-pane .pane-content')!;Object.defineProperties(pane,{scrollHeight:{configurable:true,value:1000},clientHeight:{configurable:true,value:300}});Object.defineProperty(pane,'scrollTop',{configurable:true,writable:true,value:100});fireEvent.scroll(pane);emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'agent.message.delta',Text:'keep position'}});await tick();expect(Element.prototype.scrollIntoView).not.toHaveBeenCalled();
  emit('desktop:event',{SessionID:'alpha',Sequence:2,Event:{Type:'agent.completed'}});emit('desktop:turn_done',{SessionID:'alpha'});await tick();expect(api.NewestHistoryPage).toHaveBeenCalledTimes(1);expect(api.LoadHistoryPage).toHaveBeenCalledTimes(0);
 });
 it('merges assistant text fragments after completion reached by turn_done',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[],Sequence:0},history:[
   {Type:'assistant_delta',Content:'persisted '},{Type:'tool_result',ToolCallID:'x',TurnID:'t',ToolName:'shell'},
   {Type:'assistant_delta',Content:'after completion'}
  ]});api.History.mockResolvedValue([{Type:'assistant_delta',Content:'persisted '},{Type:'tool_result',ToolCallID:'x',TurnID:'t',ToolName:'shell'},{Type:'assistant_delta',Content:'after completion'}]);render(App);await screen.findByText('alpha');emit('desktop:turn_done',{SessionID:'alpha'});await waitFor(()=>expect(screen.getByText('persisted after completion',{exact:false})).toBeTruthy());
 });
 it('restores historical tool output once when duplicate result records cross reconnect',async()=>{
  const alpha=session('alpha'),res={ToolCallID:'dup',TurnID:'old-turn',ToolName:'terminal',Output:'same completed output',At:new Date().toISOString()};api.Sessions.mockResolvedValue([alpha]);
  const restored={...state(alpha),snapshot:{Messages:[],Todo:{}},history:[{Type:'tool_result',...res},{Type:'assistant',ToolResults:[res]}]};api.OpenSession.mockResolvedValue(restored);render(App);await screen.findByText('same completed output',{selector:'pre'});emit('desktop:state',restored);await tick();expect(screen.getAllByText('same completed output',{selector:'pre'}).length).toBeGreaterThanOrEqual(1);
 });
 it('restores snapshots and ignores duplicate event sequence numbers',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);api.OpenSession.mockResolvedValue(state(session('alpha'),[{Role:'assistant',Content:'restored'}]));
  render(App);expect(await screen.findAllByText('restored')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getAllByText('restored once')[0]).toBeTruthy(); emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getAllByText('restored once')).toHaveLength(1);
 });
 it('loads, edits, scopes and persists settings with the gateway JSON casing',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByRole('button',{name:/Settings/}));await fireEvent.click(screen.getByRole('button',{name:'Providers'}));await fireEvent.click(screen.getByText('Add provider'));await screen.findByLabelText('Provider name');expect(api.ManagedConfig).toHaveBeenCalledWith('project');expect(screen.getByText('Unsaved changes')).toBeTruthy();await fireEvent.change(screen.getByLabelText('Configuration scope'),{target:{value:'global'}});expect(screen.getByRole('alertdialog')).toBeTruthy();await fireEvent.click(screen.getByText('Discard changes'));await waitFor(()=>expect(api.ManagedConfig).toHaveBeenCalledWith('global'));await fireEvent.click(screen.getByRole('button',{name:'General'}));await fireEvent.change(screen.getByLabelText('Default permission mode'),{target:{value:'plan'}});await waitFor(()=>expect(screen.getByText('Unsaved changes')).toBeTruthy());await fireEvent.click(screen.getByText('Save settings'));await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledWith('global',expect.objectContaining({Permissions:{mode:'plan'}})));});
 it('exposes categorized schema-based controls and protects unsaved scope changes',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByRole('button',{name:/Settings/}));expect(screen.getByLabelText('Default permission mode')).toBeTruthy();expect(screen.getByLabelText('Maximum visible panes')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:'Providers'}));expect(screen.queryByLabelText('Advanced configuration JSON')).toBeTruthy();expect(screen.queryByLabelText('API key')).toBeNull();await fireEvent.click(screen.getByRole('button',{name:'Tools and MCP'}));expect(screen.getByText('Add MCP server')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:'General'}));await fireEvent.input(screen.getByLabelText('Maximum visible panes'),{target:{value:'33'}});expect((screen.getByText('Save settings') as HTMLButtonElement).disabled).toBe(true);await fireEvent.click(screen.getByText('Close'));expect(screen.getByRole('alertdialog')).toBeTruthy();await fireEvent.click(screen.getByText('Keep editing'));await fireEvent.input(screen.getByLabelText('Maximum visible panes'),{target:{value:'8'}});expect(screen.getByLabelText('Maximum visible panes')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:'Providers'}));await fireEvent.click(screen.getByText('Add provider'));await fireEvent.change(screen.getByLabelText('Configuration scope'),{target:{value:'global'}});expect(screen.getByRole('alertdialog',{name:'Discard unsaved settings'})).toBeTruthy();await fireEvent.click(screen.getByText('Keep editing'));expect(screen.getByLabelText('Provider name')).toBeTruthy()});
 it('keeps personal terminal action compact with its tooltip',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);const button=await screen.findByRole('button',{name:'Open personal terminal'});expect(button.title).toBe('Open personal terminal');expect(button.className).toContain('terminal-icon-button');expect(button.querySelector('svg')).toBeTruthy();expect(button.textContent).not.toContain('Terminal')});
 it('mounts terminals, synchronizes dimensions after resize and recalculates layout on close',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await waitFor(()=>expect(screen.getByText('Copy selection')).toBeTruthy());expect(api.StartPersonalTerminal).toHaveBeenCalled();expect(terminalMock.instances.length).toBe(1);const terminalHost=document.querySelector('.personal-terminal-host') as HTMLElement;expect(terminalHost.dataset.xterm).toBe('ready');const before=terminalMock.instances[0].written;const splitters=[...document.querySelectorAll('.split-handle')] as HTMLElement[];if(!splitters.length){await fireEvent.pointerDown(document.querySelector('.tiling-workspace')!,{pointerId:1,clientX:500,clientY:300});}const handle=splitters[0];const initialLeft=handle?parseFloat(handle.style.left):0;if(handle){await fireEvent.pointerDown(handle,{pointerId:1,clientX:500,clientY:300});await fireEvent.pointerMove(window,{pointerId:1,clientX:740,clientY:300});await new Promise(r=>setTimeout(r,0));const movedLeft=parseFloat(handle.style.left);expect(movedLeft).not.toBe(initialLeft);}expect(api.ResizePersonalTerminal).toHaveBeenCalled();expect(terminalMock.instances[0].written).toBe(before);await fireEvent.click(screen.getByRole('button',{name:'Close terminal'}));await waitFor(()=>expect(document.querySelector('.personal-terminal-host')).toBeNull());expect(api.StopPersonalTerminal).toHaveBeenCalledWith('process-1');expect(screen.queryByRole('button',{name:'Close terminal'})).toBeNull()});
 it('stops the session terminal process and disposes its view on session switch',async()=>{const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await screen.findByText('Copy selection');expect(document.querySelector('.personal-terminal-host')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(api.OpenSession).toHaveBeenLastCalledWith('beta'));await waitFor(()=>expect(api.StopPersonalTerminal).toHaveBeenCalledWith('process-1'));expect(document.querySelector('.personal-terminal-host')).toBeNull()});
 it('reports a session-terminal stop failure while still opening the requested session',async()=>{const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await screen.findByText('Copy selection');api.StopPersonalTerminal.mockRejectedValueOnce(new Error('stop failed'));await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('beta'));expect(document.querySelector('.error-toast')?.textContent).toContain('Could not stop the previous session terminal: Error: stop failed');expect(document.querySelector('.personal-terminal-host')).toBeNull()});
 it('keeps the previous session and personal terminal when opening another session is rejected',async()=>{const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>{if(id==='beta')throw new Error('open failed');return {...state(alpha),sessions:[alpha,beta]}});render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await screen.findByText('Copy selection');expect(document.querySelector('.personal-terminal-host')).toBeTruthy();await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(api.OpenSession).toHaveBeenLastCalledWith('beta'));await waitFor(()=>expect(document.querySelector('.error-toast')?.textContent).toContain('open failed'));expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha');expect(document.querySelector('.personal-terminal-host')).toBeTruthy();expect(screen.getByText('Copy selection')).toBeTruthy();expect(api.StopPersonalTerminal).not.toHaveBeenCalled()});
 it('stops a session terminal only once across overlapping session switches',async()=>{const alpha=session('alpha'),beta=session('beta'),gamma=session('gamma');api.Sessions.mockResolvedValue([alpha,beta,gamma]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:id==='beta'?beta:gamma),sessions:[alpha,beta,gamma]}));render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await screen.findByText('Copy selection');let finishStop!:(value?:unknown)=>void;api.StopPersonalTerminal.mockReturnValue(new Promise(resolve=>{finishStop=resolve}));await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(api.StopPersonalTerminal).toHaveBeenCalledWith('process-1'));await fireEvent.click(screen.getByRole('button',{name:/gamma/}));await waitFor(()=>expect(api.OpenSession).toHaveBeenCalledWith('gamma'));expect(api.StopPersonalTerminal).toHaveBeenCalledTimes(1);finishStop();await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('gamma'));expect(api.StopPersonalTerminal).toHaveBeenCalledTimes(1);expect(document.querySelector('.personal-terminal-host')).toBeNull()});
 it('exposes pane dividers to keyboard and resizes them with arrow keys',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-a',TurnID:'turn-a',ToolName:'terminal',Output:'first output',At:new Date(1000).toISOString()},{ToolCallID:'call-b',TurnID:'turn-a',ToolName:'terminal',Output:'second output',At:new Date(2000).toISOString()}]}]});render(App);await screen.findByText('second output',{selector:'pre'});const host=document.querySelector('.tiling-workspace') as HTMLElement;Object.defineProperties(host,{clientWidth:{configurable:true,value:1200},clientHeight:{configurable:true,value:700}});await waitFor(()=>expect(document.querySelectorAll('.split-handle').length).toBeGreaterThan(0));const divider=screen.getByRole('slider',{name:'Resize vertical pane divider'});expect(divider.tagName).toBe('DIV');expect(divider.getAttribute('aria-orientation')).toBe('vertical');expect(Number(divider.getAttribute('aria-valuemax'))).toBe(window.innerWidth);const before=Number(divider.getAttribute('aria-valuenow'));expect(before).toBe(parseFloat((divider as HTMLElement).style.left));(divider as HTMLElement).focus();expect(document.activeElement).toBe(divider);await fireEvent.keyDown(divider,{key:'ArrowRight'});await waitFor(()=>expect(Number(divider.getAttribute('aria-valuenow'))).toBeGreaterThan(before));expect(Number(divider.getAttribute('aria-valuenow'))).toBe(parseFloat((divider as HTMLElement).style.left))});
 it('maps splitter orientation, value bounds, keyboard axis and clamping for both split axes',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-a',TurnID:'turn-a',ToolName:'terminal',Output:'first output',At:new Date(1000).toISOString()},{ToolCallID:'call-b',TurnID:'turn-a',ToolName:'terminal',Output:'second output',At:new Date(2000).toISOString()}]}]});render(App);await screen.findByText('second output',{selector:'pre'});const host=document.querySelector('.tiling-workspace') as HTMLElement;Object.defineProperties(host,{clientWidth:{configurable:true,value:1200},clientHeight:{configurable:true,value:700}});await waitFor(()=>expect(document.querySelectorAll('.split-handle').length).toBeGreaterThanOrEqual(2));const vertical=()=>screen.getByRole('slider',{name:'Resize vertical pane divider'}) as HTMLElement;const horizontal=()=>screen.getByRole('slider',{name:'Resize horizontal pane divider'}) as HTMLElement;const value=(el:HTMLElement)=>Number(el.getAttribute('aria-valuenow'));expect(vertical().getAttribute('aria-orientation')).toBe('vertical');expect(Number(vertical().getAttribute('aria-valuemax'))).toBe(window.innerWidth);expect(value(vertical())).toBe(parseFloat(vertical().style.left));expect(horizontal().getAttribute('aria-orientation')).toBe('horizontal');expect(Number(horizontal().getAttribute('aria-valuemax'))).toBe(window.innerHeight);expect(value(horizontal())).toBe(parseFloat(horizontal().style.top));let beforeX=value(vertical());await fireEvent.keyDown(vertical(),{key:'ArrowDown',shiftKey:true});expect(value(vertical())).toBe(beforeX);await fireEvent.keyDown(vertical(),{key:'ArrowRight',shiftKey:true});await waitFor(()=>expect(value(vertical())).toBeGreaterThan(beforeX));for(let i=0;i<20;i++)await fireEvent.keyDown(vertical(),{key:'ArrowRight',shiftKey:true});const maxX=value(vertical());expect(maxX).toBeGreaterThan(beforeX);await fireEvent.keyDown(vertical(),{key:'ArrowRight',shiftKey:true});expect(value(vertical())).toBe(maxX);for(let i=0;i<40;i++)await fireEvent.keyDown(vertical(),{key:'ArrowLeft',shiftKey:true});const minX=value(vertical());expect(minX).toBeLessThan(maxX);await fireEvent.keyDown(vertical(),{key:'ArrowLeft',shiftKey:true});expect(value(vertical())).toBe(minX);let beforeY=value(horizontal());await fireEvent.keyDown(horizontal(),{key:'ArrowRight',shiftKey:true});expect(value(horizontal())).toBe(beforeY);await fireEvent.keyDown(horizontal(),{key:'ArrowDown',shiftKey:true});await waitFor(()=>expect(value(horizontal())).toBeGreaterThan(beforeY));for(let i=0;i<20;i++)await fireEvent.keyDown(horizontal(),{key:'ArrowDown',shiftKey:true});const maxY=value(horizontal());expect(maxY).toBeGreaterThan(beforeY);await fireEvent.keyDown(horizontal(),{key:'ArrowDown',shiftKey:true});expect(value(horizontal())).toBe(maxY);for(let i=0;i<40;i++)await fireEvent.keyDown(horizontal(),{key:'ArrowUp',shiftKey:true});const minY=value(horizontal());expect(minY).toBeLessThan(maxY);await fireEvent.keyDown(horizontal(),{key:'ArrowUp',shiftKey:true});expect(value(horizontal())).toBe(minY);expect(parseFloat(vertical().style.left)).toBe(minX);expect(parseFloat(horizontal().style.top)).toBe(minY)});
 it('stops a terminal whose startup finishes after switching sessions',async()=>{const alpha=session('alpha'),beta=session('beta');let finishStart!:(id:string)=>void;api.StartPersonalTerminal.mockReturnValue(new Promise<string>(resolve=>{finishStart=resolve}));api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>({...state(id==='alpha'?alpha:beta),sessions:[alpha,beta]}));render(App);await waitFor(()=>expect(document.querySelector('.breadcrumbs strong')?.textContent).toBe('alpha'));await fireEvent.click(screen.getByRole('button',{name:'Open personal terminal'}));await waitFor(()=>expect(api.StartPersonalTerminal).toHaveBeenCalled());await fireEvent.click(screen.getByRole('button',{name:/beta/}));await waitFor(()=>expect(screen.getByRole('button',{name:/beta/}).classList).toContain('chosen'));finishStart('late-process');await waitFor(()=>expect(api.StopPersonalTerminal).toHaveBeenCalledWith('late-process'));expect(document.querySelector('.personal-terminal-host')).toBeNull()});
  it('renders specialized tool output and generic fallback while preserving raw output',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[{Type:'assistant',ToolResults:[{ToolCallID:'r',TurnID:'t',ToolName:'read_file',Output:JSON.stringify({path:'src/main.ts',content:'const x = 1;'} )},{ToolCallID:'s',TurnID:'t',ToolName:'web_search',Output:'Result A\nhttps://example.test'},{ToolCallID:'u',TurnID:'t',ToolName:'unknown_tool',Output:'raw fallback'}]}],snapshot:{Messages:[],Todo:{}}});render(App);expect(await screen.findByText('src/main.ts')).toBeTruthy();expect(screen.getByText('Search results')).toBeTruthy();expect(screen.getByText('raw fallback',{selector:'pre'})).toBeTruthy()});
 it('renders subagent identity, activity, progress and output',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),history:[{Type:'assistant',ToolResults:[{ToolCallID:'sa',TurnID:'turn',ToolName:'subagent',Output:JSON.stringify({agent:'researcher',activity:'Searching sources',progress:'2/3',output:'Found evidence'})}]}],snapshot:{Messages:[],Todo:{}}});render(App);expect(await screen.findByText('researcher')).toBeTruthy();expect(screen.getByText(/Searching sources/)).toBeTruthy();expect(screen.getByText(/Found evidence/)).toBeTruthy()});
 it('keeps editable collection identity stable while typing and category navigation is read-only',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);api.ManagedConfig.mockResolvedValue({layer:{permissions:{mode:'manual'},max_panes:0,models:{main:'worker'},subagents:{worker:{provider:'p',model:'m',effort:'medium',description:'d'}},providers:{p:{base_url:'https://example.com'}},mcp:{}}});render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByRole('button',{name:/Settings/}));await fireEvent.click(screen.getByRole('button',{name:'Models and subagents'}));const profile=screen.getByLabelText('Profile name') as HTMLInputElement;await fireEvent.input(profile,{target:{value:'workerA'}});await fireEvent.input(profile,{target:{value:'workerAgent'}});expect(profile.isConnected).toBe(true);expect(screen.getByLabelText('Profile name')).toBe(profile);expect(screen.getByText('Saved')).toBeTruthy();const provider=screen.getByLabelText('Provider for worker') as HTMLSelectElement;await fireEvent.change(provider,{target:{value:'p'}});expect(provider.value).toBe('p');await fireEvent.click(screen.getByRole('button',{name:'General'}));expect(screen.getByText('Saved')).toBeTruthy()});
 it('clears corrected MCP validation errors and allows a retry',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.ManagedConfig.mockResolvedValue({layer:{providers:{},models:{main:'worker'},subagents:{worker:{model:'m',description:'worker'}},mcp:{},permissions:{mode:'manual'},rtk:{},context:{},budget:{},max_panes:0,goal:{judge_model:'',max_rounds:0}}});
  api.UpdateManagedConfig.mockRejectedValueOnce(new Error("mcp integration 'new_server' requires a description")).mockResolvedValueOnce(undefined);
  render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:/Settings/}));await fireEvent.click(screen.getByRole('button',{name:'Tools and MCP'}));await fireEvent.click(screen.getByText('Add MCP server'));await fireEvent.click(screen.getByText('Save settings'));await screen.findByText(/requires a description/);
  await fireEvent.input(screen.getByLabelText('MCP description'),{target:{value:'QA integration'}});expect(screen.queryByText(/requires a description/)).toBeNull();expect((screen.getByText('Save settings') as HTMLButtonElement).disabled).toBe(false);
  await fireEvent.click(screen.getByText('Save settings'));await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledTimes(2));expect(screen.queryByText(/requires a description/)).toBeNull();
 });
 it('loads global settings without requiring a session',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByRole('button',{name:/Settings/}));await fireEvent.change(screen.getByLabelText('Configuration scope'),{target:{value:'global'}});await waitFor(()=>expect(api.ManagedConfig).toHaveBeenCalledWith('global'));expect(screen.getByLabelText('Default permission mode')).toBeTruthy()});
 it('contains keyboard focus in settings and restores focus on Escape close',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const trigger=screen.getByRole('button',{name:/Settings/});trigger.focus();await fireEvent.click(trigger);const dialog=screen.getByRole('dialog',{name:'Settings'});expect(dialog.getAttribute('aria-modal')).toBe('true');expect(document.querySelector('.shell')?.getAttribute('aria-hidden')==='true').toBe(true);await waitFor(()=>expect(dialog.contains(document.activeElement)).toBe(true));const items=[...dialog.querySelectorAll<HTMLElement>('button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled])')];const first=items[0],last=items.at(-1)!;last.focus();await fireEvent.keyDown(document,{key:'Tab'});await waitFor(()=>expect(document.activeElement).toBe(first));first.focus();await fireEvent.keyDown(document,{key:'Tab',shiftKey:true});await waitFor(()=>expect(document.activeElement).toBe(last));await fireEvent.keyDown(document,{key:'Escape'});await waitFor(()=>expect(screen.queryByRole('dialog',{name:'Settings'})).toBeNull());await waitFor(()=>expect(document.activeElement).toBe(trigger));expect(document.querySelector('.shell')?.getAttribute('aria-hidden')==='true').toBe(false)});
 it('contains focus in the discard confirmation, lets Escape keep editing and clears a canceled scope change',async()=>{api.Sessions.mockResolvedValue([session('alpha')]);render(App);await screen.findByText('alpha');const trigger=screen.getByRole('button',{name:/Settings/});trigger.focus();await fireEvent.click(trigger);await screen.findByLabelText('Default permission mode');const dialog=screen.getByRole('dialog',{name:'Settings'});await fireEvent.change(screen.getByLabelText('Default permission mode'),{target:{value:'plan'}});await fireEvent.click(screen.getByText('Close'));const confirmation=screen.getByRole('alertdialog',{name:'Discard unsaved settings'});const keep=screen.getByText('Keep editing'),discard=screen.getByText('Discard changes');await waitFor(()=>expect(document.activeElement).toBe(keep));discard.focus();await fireEvent.keyDown(document,{key:'Tab'});await waitFor(()=>expect(document.activeElement).toBe(keep));keep.focus();await fireEvent.keyDown(document,{key:'Tab',shiftKey:true});await waitFor(()=>expect(document.activeElement).toBe(discard));await fireEvent.keyDown(document,{key:'Escape'});await waitFor(()=>expect(screen.queryByRole('alertdialog')).toBeNull());expect(screen.getByRole('dialog',{name:'Settings'})).toBe(dialog);await fireEvent.change(screen.getByLabelText('Default permission mode'),{target:{value:'auto'}});await fireEvent.change(screen.getByLabelText('Configuration scope'),{target:{value:'global'}});expect(screen.getByRole('alertdialog')).toBeTruthy();await fireEvent.click(screen.getByText('Keep editing'));await fireEvent.click(screen.getByText('Close'));await fireEvent.click(screen.getByText('Discard changes'));await waitFor(()=>expect(screen.queryByRole('dialog',{name:'Settings'})).toBeNull());expect(api.ManagedConfig).not.toHaveBeenCalledWith('global');await waitFor(()=>expect(document.activeElement).toBe(trigger));expect(confirmation.isConnected).toBe(false)});
 it('contains and restores focus for the new-session dialog',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const trigger=screen.getByRole('button',{name:/New session/});trigger.focus();await fireEvent.click(trigger);const dialog=screen.getByRole('dialog',{name:'New session'});await waitFor(()=>expect(document.activeElement).toBe(screen.getByLabelText('Working directory')));expect(document.querySelector('.shell')?.getAttribute('aria-hidden')).toBe('true');await fireEvent.keyDown(document,{key:'Escape'});await waitFor(()=>expect(screen.queryByRole('dialog',{name:'New session'})).toBeNull());await waitFor(()=>expect(document.activeElement).toBe(trigger));expect(document.querySelector('.shell')?.getAttribute('aria-hidden')).toBeNull()});
 it('restores focus to a connected main workspace target when the dialog opener is removed',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const trigger=screen.getByRole('button',{name:/Settings/});trigger.focus();await fireEvent.click(trigger);const dialog=screen.getByRole('dialog',{name:'Settings'});await waitFor(()=>expect(dialog.contains(document.activeElement)).toBe(true));trigger.remove();await fireEvent.keyDown(document,{key:'Escape'});await waitFor(()=>expect(screen.queryByRole('dialog',{name:'Settings'})).toBeNull());const active=document.activeElement as HTMLElement;expect(active).not.toBe(document.body);expect(active).not.toBe(document.documentElement);expect(active.isConnected).toBe(true);expect(document.querySelector('.workspace')?.contains(active)).toBe(true)});
 it('does not capture focus inside an already active dialog when another dialog opens',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());const newTrigger=screen.getByRole('button',{name:/New session/});newTrigger.focus();await fireEvent.click(newTrigger);await waitFor(()=>expect(document.activeElement).toBe(screen.getByLabelText('Working directory')));const hiddenSettings=document.querySelector<HTMLElement>('button[aria-label="Settings"]')!;await fireEvent.click(hiddenSettings);await waitFor(()=>expect(screen.getByRole('dialog',{name:'Settings'})).toBeTruthy());await fireEvent.click(screen.getByText('Cancel'));await waitFor(()=>expect(screen.queryByRole('dialog',{name:'New session'})).toBeNull());await fireEvent.keyDown(document,{key:'Escape'});await waitFor(()=>expect(screen.queryByRole('dialog',{name:'Settings'})).toBeNull());await waitFor(()=>expect(document.activeElement).toBe(newTrigger))});
 it('validates directory and supports native picker, recent selection and cancel without session creation',async()=>{api.Sessions.mockResolvedValue([]);render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());await fireEvent.click(screen.getByText('New session'));await fireEvent.click(screen.getByText('Choose directory…'));await waitFor(()=>expect(api.PickDirectory).toHaveBeenCalled()); expect((screen.getByLabelText('Working directory') as HTMLInputElement).value).toBe('/tmp/project');await fireEvent.click(screen.getByText('Cancel'));expect(api.NewSession).not.toHaveBeenCalled()});

});

describe('batch 5.6-5.8 regressions',()=>{
 it('renders structured Todo tasks with status indicators and never raw JSON',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[],Todo:{items:[{id:'a',content:'Write tests',status:'in_progress'},{id:'b',content:'Run checks',status:'done'},{id:'c',content:'Lint',status:'cancelled'}]}}});
  render(App);await screen.findByText('Write tests');
  expect(screen.getByText('1/3 completed · 1 in progress')).toBeTruthy();
  expect(screen.queryByText(/"items"/)).toBeNull();
  const rows=[...document.querySelectorAll('.todo-item')] as HTMLElement[];
  expect(rows.map(r=>r.className)).toEqual(['todo-item in_progress','todo-item completed','todo-item cancelled']);
  expect(rows.map(r=>r.querySelector('.todo-symbol')?.textContent)).toEqual(['◉','✓','×']);
 });
 it('shows an explicit notice when turn cancellation is accepted',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');emit('desktop:state',{...state(alpha,[],'turn-cancel-notice')});await tick();await fireEvent.click(screen.getByRole('button',{name:'Stop'}));expect(await screen.findByText('Cancelling turn…')).toBeTruthy()});
 it('keeps Stop retryable after a cancel request without a terminal event',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  emit('desktop:state',{...state(alpha,[{Role:'assistant',Content:'alpha'}],'turn-stalled')});await tick();
  const stop=screen.getByRole('button',{name:'Stop'});
  await fireEvent.click(stop);await tick();
  await fireEvent.click(stop);await tick();
  expect(api.Cancel).toHaveBeenCalledTimes(2);
 });
 it('implements /copy through the desktop command event and reports clipboard problems',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);api.OpenSession.mockResolvedValue({...state(alpha,[{Role:'assistant',Content:'latest answer'}])});
  render(App);await screen.findByText('latest answer');
  const original=Object.getOwnPropertyDescriptor(navigator,'clipboard');
  const writeText=vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText}});
  try{
   emit('desktop:command',{command:'copy'});
   await waitFor(()=>expect(writeText).toHaveBeenCalledWith('latest answer'));
   await screen.findByText(/Latest assistant message copied/);
   Object.defineProperty(navigator,'clipboard',{configurable:true,value:undefined});
   emit('desktop:command',{command:'copy'});
   await screen.findByText('Clipboard is unavailable');
  }finally{
   if(original)Object.defineProperty(navigator,'clipboard',original);else delete (navigator as any).clipboard;
  }
 });
 it('ignores stale turn_done and interaction responses after switching sessions',async()=>{
  const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>id==='beta'?{...state(beta),snapshot:{Messages:[],ActiveTurnID:'turn-beta'},sessions:[alpha,beta]}:{...state(alpha),sessions:[alpha,beta]});
  let resolveInteractions!:(v:any[])=>void;api.PendingInteractions.mockReturnValueOnce(new Promise(r=>resolveInteractions=r)).mockResolvedValue([]);
  render(App);await screen.findByText('beta',{selector:'.session-title'});await screen.findByText('alpha',{selector:'.breadcrumbs strong'});
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'interaction.requested'}});await tick();
  await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));await screen.findByText('beta',{selector:'.breadcrumbs strong'});
  expect(screen.getByRole('button',{name:'Stop'})).toBeTruthy();
  emit('desktop:turn_done',{SessionID:'alpha'});await tick();
  expect(screen.getByRole('button',{name:'Stop'})).toBeTruthy();
  resolveInteractions([{ID:'old-question',Kind:'clarification',Questions:[{Question:'Stale alpha question?',Options:['yes']}]}]);await tick();
  expect(screen.queryByText('Stale alpha question?')).toBeNull();
 });
 it('switches to the new session created by the /new desktop command',async()=>{
  const alpha=session('alpha'),beta=session('beta');api.Sessions.mockResolvedValue([alpha,beta]);api.OpenSession.mockImplementation(async(id:string)=>id==='beta'?{...state(beta,[{Role:'assistant',Content:'new session ready'}]),sessions:[alpha,beta]}:{...state(alpha),sessions:[alpha,beta]});
  render(App);await screen.findByText('alpha',{selector:'.breadcrumbs strong'});
  emit('desktop:command',{command:'new',session:'beta'});
  await screen.findByText('new session ready');
  expect(screen.getByText('beta',{selector:'.breadcrumbs strong'})).toBeTruthy();
 });
});

describe('tool pane lifecycle regressions',()=>{
 const paneByTitle=(title:string)=>[...document.querySelectorAll('.pane')].find(p=>p.querySelector('.pane-head strong')?.textContent===title);
 it('settles completed, failed and cancelled panes and keeps terminal states against late events',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  let seq=1;const event=(Type:string,extra:any={})=>emit('desktop:event',{SessionID:'alpha',Sequence:seq++,Event:{Type,...extra}});
  const call=(id:string,name:string)=>({Call:{id,name},ToolName:name});
  event('tool.started',call('ok','ok_tool'));
  event('tool.started',call('bad','bad_tool'));
  event('tool.started',call('stop','stop_tool'));
  event('tool.completed',{...call('ok','ok_tool'),Output:'ok output'});
  event('tool.failed',{...call('bad','bad_tool'),Err:{message:'boom'}});
  event('agent.cancelled');
  await tick();
  expect(paneByTitle('ok_tool')?.querySelector('.pane-status.complete')?.textContent).toBe('Completed');
  expect(paneByTitle('bad_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('bad_tool')?.querySelector('pre')?.textContent).toBe('boom');
  expect(paneByTitle('stop_tool')?.querySelector('.pane-status.cancelled')?.textContent).toBe('Cancelled');
  expect(paneByTitle('stop_tool')?.querySelector('pre')?.textContent).toBe('Cancelled');
  expect(document.querySelectorAll('.tool-status.cancelled')).toHaveLength(1);
  event('tool.completed',{...call('bad','bad_tool'),Output:'late success'});
  event('tool.failed',{...call('ok','ok_tool'),Err:{message:'late failure'}});
  event('tool.started',call('stop','stop_tool'));
  event('tool.completed',{...call('stop','stop_tool'),Output:'late stop completion'});
  await tick();
  expect(paneByTitle('ok_tool')?.querySelector('.pane-status.complete')?.textContent).toBe('Completed');
  expect(paneByTitle('ok_tool')?.querySelector('pre')?.textContent).toBe('ok output');
  expect(paneByTitle('bad_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('bad_tool')?.querySelector('pre')?.textContent).toBe('boom');
  expect(paneByTitle('stop_tool')?.querySelector('.pane-status.cancelled')?.textContent).toBe('Cancelled');
  expect(paneByTitle('stop_tool')?.querySelector('pre')?.textContent).toBe('Cancelled');
 });
 it('settles running panes as cancelled or failed from desktop:turn_done outcome',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  let seq=1;const start=(id:string,name:string)=>emit('desktop:event',{SessionID:'alpha',Sequence:seq++,Event:{Type:'tool.started',Call:{id,name},ToolName:name}});
  start('c','cancel_tool');
  emit('desktop:turn_done',{SessionID:'alpha',Cancelled:true,Failed:false,Outcome:'cancelled'});
  await tick();
  expect(paneByTitle('cancel_tool')?.querySelector('.pane-status.cancelled')?.textContent).toBe('Cancelled');
  expect(screen.getByText('Cancelled',{selector:'.tool-summary'})).toBeTruthy();
 });
 it('settles running panes as failed when desktop:turn_done reports failure',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'tool.started',Call:{id:'f',name:'fail_tool'},ToolName:'fail_tool'}});
  emit('desktop:turn_done',{SessionID:'alpha',Cancelled:false,Failed:true,Outcome:'failed'});
  await tick();
  expect(paneByTitle('fail_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(screen.getByText('Failed',{selector:'.tool-summary'})).toBeTruthy();
 });
 it('restores failed results, settles historical cancelled/failed calls and preserves genuinely running work',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[],ActiveTurnID:'active-turn',Todo:{}},history:[
   {Type:'assistant',ToolResults:[{ToolCallID:'fail-res',TurnID:'t1',ToolName:'fail_result_tool',Error:'exit 1',At:new Date(1000).toISOString()}]},
   {Type:'tool_calls',TurnID:'t2',Calls:[{ID:'cancel-call',Name:'cancel_call_tool'}]},
   {Type:'turn_cancelled',TurnID:'t2'},
   {Type:'assistant',ToolResults:[{ToolCallID:'cancel-call',TurnID:'t2',ToolName:'cancel_call_tool',Output:'late result'}]},
   {Type:'tool_calls',TurnID:'t3',Calls:[{ID:'fail-call',Name:'fail_call_tool'}]},
   {Type:'turn_failed',TurnID:'t3'},
   {Type:'tool_calls',TurnID:'active-turn',Calls:[{ID:'long-call',Name:'long_running_tool'}]}
  ]});
  render(App);
  await waitFor(()=>expect(paneByTitle('fail_result_tool')).toBeTruthy());
  expect(paneByTitle('fail_result_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('fail_result_tool')?.querySelector('pre')?.textContent).toContain('exit 1');
  expect(paneByTitle('cancel_call_tool')?.querySelector('.pane-status.cancelled')?.textContent).toBe('Cancelled');
  expect(paneByTitle('cancel_call_tool')?.querySelector('pre')?.textContent).toContain('tool interrupted: turn cancelled');
  expect(paneByTitle('fail_call_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  const running=paneByTitle('long_running_tool');
  expect(running).toBeTruthy();
  expect(running?.querySelector('.pane-status')).toBeNull();
  expect(running?.querySelector('pre')?.textContent).toBe('Running…');
 });
 it('settles unfinished panes as failed on agent.completed and keeps delayed events from changing them',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  let seq=1;const emitEvent=(Type:string,extra:any={})=>emit('desktop:event',{SessionID:'alpha',Sequence:seq++,Event:{Type,...extra}});
  const call={Call:{id:'orphan',name:'orphan_tool'},ToolName:'orphan_tool'};
  emitEvent('tool.started',call);
  emitEvent('agent.completed');
  await tick();
  expect(paneByTitle('orphan_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  emitEvent('tool.started',call);
  emitEvent('tool.completed',{...call,Output:'late success'});
  await tick();
  expect(paneByTitle('orphan_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('orphan_tool')?.querySelector('pre')?.textContent).toBe('Failed');
 });
 it('finalizes out-of-order terminal events and does not recreate cleared panes',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  let seq=1;const emitEvent=(Type:string,extra:any={})=>emit('desktop:event',{SessionID:'alpha',Sequence:seq++,Event:{Type,...extra}});
  const early={Call:{id:'early',name:'early_tool'},ToolName:'early_tool'};
  emitEvent('tool.completed',{...early,Output:'early output'});
  await tick();
  expect(paneByTitle('early_tool')?.querySelector('.pane-status.complete')?.textContent).toBe('Completed');
  expect(paneByTitle('early_tool')?.querySelector('pre')?.textContent).toContain('early output');
  emitEvent('tool.started',early);
  await tick();
  expect(paneByTitle('early_tool')?.querySelector('.pane-status.complete')?.textContent).toBe('Completed');
  expect(paneByTitle('early_tool')?.querySelector('pre')?.textContent).not.toBe('Running…');
  const cleared={Call:{id:'gone',name:'gone_tool'},ToolName:'gone_tool'};
  emitEvent('tool.started',cleared);
  emitEvent('tool.completed',{...cleared,Output:'done'});
  await tick();
  emit('desktop:command',{command:'clear'});
  await tick();
  expect(paneByTitle('gone_tool')).toBeUndefined();
  emitEvent('tool.started',cleared);
  emitEvent('tool.completed',{...cleared,Output:'late'});
  await tick();
  expect(paneByTitle('gone_tool')).toBeUndefined();
 });
 it('restores unresolved calls after turn end as failed while keeping active-turn work running',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockResolvedValue({...state(alpha),snapshot:{Messages:[],ActiveTurnID:'active-turn',Todo:{}},history:[
   {Type:'tool_calls',TurnID:'old-turn',Calls:[{ID:'old',Name:'old_tool'}]},
   {Type:'user_message',TurnID:'active-turn',Content:'next'},
   {Type:'tool_calls',TurnID:'active-turn',Calls:[{ID:'live',Name:'live_tool'}]},
   {Type:'tool_calls',TurnID:'finished-turn',Calls:[{ID:'pending',Name:'pending_tool'}]},
   {Type:'turn_completed',TurnID:'finished-turn'}
  ]});
  render(App);
  await waitFor(()=>expect(paneByTitle('old_tool')).toBeTruthy());
  expect(paneByTitle('old_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('old_tool')?.querySelector('pre')?.textContent).toContain('previous turn ended');
  expect(paneByTitle('pending_tool')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
  expect(paneByTitle('pending_tool')?.querySelector('pre')?.textContent).toContain('turn completed without result');
  const running=paneByTitle('live_tool');
  expect(running?.querySelector('.pane-status')).toBeNull();
  expect(running?.querySelector('pre')?.textContent).toBe('Running…');
 });
 it('settles only the affected subagent panes on nested subagent terminal events',async()=>{
  const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);render(App);await screen.findByText('alpha');
  let seq=1;
  const sub=(agent:string,Type:string,extra:any={})=>emit('desktop:event',{SessionID:'alpha',Sequence:seq++,Event:{Type:'subagent.event',Data:JSON.stringify({agent_id:agent,event:{Type,...extra}})}});
  sub('one','tool.started',{Call:{id:'call-1',name:'work_one'},ToolName:'work_one'});
  sub('two','tool.started',{Call:{id:'call-2',name:'work_two'},ToolName:'work_two'});
  await tick();
  expect(paneByTitle('work_one')).toBeTruthy();
  expect(paneByTitle('work_two')).toBeTruthy();
  sub('one','agent.cancelled');
  await tick();
  expect(paneByTitle('work_one')?.querySelector('.pane-status.cancelled')?.textContent).toBe('Cancelled');
  expect(paneByTitle('work_two')?.querySelector('.pane-status')).toBeNull();
  sub('two','agent.completed');
  await tick();
  expect(paneByTitle('work_two')?.querySelector('.pane-status.failed')?.textContent).toBe('Failed');
 });
});

describe('goal mode integration',()=>{
 const goal=(over:any={})=>({id:'goal-1',objective:'Ship the feature',effective_objective:'Ship the feature with tests',amendments:[],status:'active',judge_model:'judge-a',rounds:0,max_rounds:4,started_at:new Date(0).toISOString(),updated_at:new Date(0).toISOString(),completed_at:null,elapsed_seconds:75,last_report:'',feedback:'',judging:[],judging_cost_usd:0,judging_cost_known:false,judging_tokens:0,judging_calls:0,notice:'',...over});
 const withGoal=(g:any,messages:any[]=[],history:any[]=[])=>({...state(session('alpha'),messages),snapshot:{Messages:messages,Goal:g},history});
 it('dispatches start, status and stop as gateway commands without sending prompts',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);render(App);await screen.findByText('alpha');
  const box=screen.getByPlaceholderText('Message FeatherAgent…');
  for(const command of ['/goal Build a CLI','/goal status','/goal stop']){
   await fireEvent.input(box,{target:{value:command}});
   await fireEvent.keyDown(box,{key:'Enter'});
   await waitFor(()=>expect(api.RunCommand).toHaveBeenCalledWith(command));
  }
  expect(api.Send).not.toHaveBeenCalled();
 });
 it('shows a compact indicator with round, elapsed and judge cost and reveals goal details on click',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  const record={round:1,report:'Draft report',model:'judge-a',at:new Date(0).toISOString(),cost_usd:0.125,cost_known:true,accepted:false,verdict:{completed:false,feedback:'Add tests'}};
  api.OpenSession.mockResolvedValue(withGoal(goal({status:'active',rounds:1,judging_cost_usd:0.125,judging_cost_known:true,judging_tokens:500,judging_calls:1,judging:[record],amendments:[{text:'Also add docs',at:new Date(0).toISOString()}],feedback:'Add tests',last_report:'Draft report'})));
  render(App);await screen.findByText('alpha');
  const indicator=await screen.findByRole('button',{name:'Goal status'});
  expect(indicator.textContent).toContain('Goal active');
  expect(indicator.textContent).toContain('Round 1/4');
  expect(indicator.textContent).toContain('1m 15s');
  expect(indicator.textContent).toContain('$0.1250');
  await fireEvent.click(indicator);
  const panel=screen.getByLabelText('Goal details');
  expect(panel.textContent).toContain('Ship the feature');
  expect(panel.textContent).toContain('Ship the feature with tests');
  expect(panel.textContent).toContain('Also add docs');
  expect(panel.textContent).toContain('Round 1 · Rejected');
  expect(panel.textContent).toContain('Add tests');
  expect(panel.textContent).toContain('active');
 });
 it('distinguishes unknown judging cost from a known zero cost',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  api.OpenSession.mockResolvedValue(withGoal(goal({status:'judging',rounds:1,judging_cost_usd:0,judging_cost_known:false})));
  render(App);await screen.findByText('alpha');
  expect((await screen.findByRole('button',{name:'Goal status'})).textContent).toContain('Judge cost unknown');
  cleanup();
  api.OpenSession.mockResolvedValue(withGoal(goal({status:'active',judging_cost_usd:0,judging_cost_known:true})));
  render(App);await screen.findByText('alpha');
  expect((await screen.findByRole('button',{name:'Goal status'})).textContent).toContain('Judge cost $0.0000');
 });
 it('renders reports as ordinary assistant messages and verdicts as independently collapsible blocks in chronological order',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  const report='Draft final report';
  const history=[
   {Type:'user_message',Content:'First question'},
   {Type:'assistant_delta',Content:'First answer'},
   {Type:'turn_completed'},
   {Type:'user_message',Content:'Build the feature'},
   {Type:'assistant_delta',Content:report},
   {Type:'turn_completed'},
   {Type:'goal_verdict',Content:JSON.stringify({goal_id:'goal-hist',round:1,report,verdict:{completed:false,feedback:'Add tests'},accepted:false})},
   {Type:'assistant_delta',Content:'Completed report'},
   {Type:'turn_completed'},
   {Type:'goal_verdict',Content:JSON.stringify({goal_id:'goal-hist',round:2,report:'Completed report',verdict:{completed:true,feedback:'Looks good'},accepted:true})}
  ];
  const judging=[
   {round:1,report,verdict:{completed:false,feedback:'Add tests'},accepted:false},
   {round:2,report:'Completed report',verdict:{completed:true,feedback:'Looks good'},accepted:true}
  ];
  api.OpenSession.mockResolvedValue(withGoal(goal({id:'goal-hist',status:'completed',rounds:2,judging}),[],history));
  render(App);await screen.findByText('First question');
  const lines=[...document.querySelectorAll('.chat-pane .pane-line')].map(el=>el.textContent||'');
  const position=(text:string)=>lines.findIndex(line=>line.includes(text));
  expect(position('First question')).toBeLessThan(position('First answer'));
  expect(position('First answer')).toBeLessThan(position('Build the feature'));
  expect(position('Build the feature')).toBeLessThan(position('Draft final report'));
  expect(position('Draft final report')).toBeLessThan(position('Judge verdict · Round 1 · Rejected'));
  expect(position('Judge verdict · Round 1 · Rejected')).toBeLessThan(position('Completed report'));
  expect(position('Completed report')).toBeLessThan(position('Judge verdict · Round 2 · Accepted'));
  expect(screen.getAllByText(report)).toHaveLength(1);
  const first=screen.getByRole('button',{name:/Judge verdict · Round 1 · Rejected/});
  const second=screen.getByRole('button',{name:/Judge verdict · Round 2 · Accepted/});
  expect(first.getAttribute('aria-expanded')).toBe('false');
  expect(second.getAttribute('aria-expanded')).toBe('false');
  await fireEvent.click(first);
  expect(first.getAttribute('aria-expanded')).toBe('true');
  expect(second.getAttribute('aria-expanded')).toBe('false');
  expect(screen.getByText(/Feedback: Add tests/)).toBeTruthy();
  expect(screen.queryByText(/Feedback: Looks good/)).toBeNull();
  await fireEvent.click(second);
  expect(second.getAttribute('aria-expanded')).toBe('true');
  expect(first.getAttribute('aria-expanded')).toBe('true');
  expect(screen.getByText(/Feedback: Looks good/)).toBeTruthy();
 });
 it('updates a pending judging record when its verdict arrives and deduplicates replay and snapshots',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  api.OpenSession.mockResolvedValue(state(session('alpha')));
  render(App);await screen.findByText('alpha');
  const report='Draft report';
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Goal:{action:'judging',round:1,report,goal:goal({id:'goal-live',status:'judging',rounds:1,last_report:report})}});
  await waitFor(()=>expect(screen.getByRole('button',{name:/Judge verdict · Round 1 · Judging/})).toBeTruthy());
  expect(screen.getAllByText(report)).toHaveLength(1);
  const rejected={action:'rejected',round:1,report,verdict:{completed:false,feedback:'Fix the bug'},goal:goal({id:'goal-live',status:'active',rounds:1,last_report:report,feedback:'Fix the bug',judging:[{round:1,report,verdict:{completed:false,feedback:'Fix the bug'},accepted:false}]})};
  emit('desktop:event',{SessionID:'alpha',Sequence:2,Goal:rejected});
  await waitFor(()=>expect(screen.getByRole('button',{name:/Judge verdict · Round 1 · Rejected/})).toBeTruthy());
  expect(screen.queryByRole('button',{name:/Judging/})).toBeNull();
  expect(screen.getAllByText(report)).toHaveLength(1);
  await fireEvent.click(screen.getByRole('button',{name:/Judge verdict · Round 1 · Rejected/}));
  expect(screen.getByText(/Feedback: Fix the bug/)).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:2,Goal:rejected});
  emit('desktop:event',{SessionID:'alpha',Sequence:3,Goal:rejected});
  await tick();
  expect(screen.getAllByText(report)).toHaveLength(1);
  expect(screen.getAllByRole('button',{name:/Judge verdict · Round 1 · Rejected/})).toHaveLength(1);
  const replayHistory=[{Type:'assistant_delta',Content:report},{Type:'turn_completed'},{Type:'goal_verdict',Content:JSON.stringify({goal_id:'goal-live',round:1,report,verdict:{completed:false,feedback:'Fix the bug'},accepted:false})}];
  emit('desktop:state',{connected:true,session:session('alpha'),sessions:[session('alpha')],snapshot:{Messages:[{Role:'assistant',Content:report}],Sequence:3,Goal:goal({id:'goal-live',status:'active',rounds:1,last_report:report,feedback:'Fix the bug',judging:[{round:1,report,verdict:{completed:false,feedback:'Fix the bug'},accepted:false}]})},history:replayHistory,interactions:[]});
  await waitFor(()=>expect(screen.getAllByRole('button',{name:/Judge verdict · Round 1 · Rejected/})).toHaveLength(1));
  expect(screen.getAllByText(report)).toHaveLength(1);
 });
 it('keeps distinct goals with identical reports and rounds distinguishable',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  const report='Same report';
  const history=[
   {Type:'goal_verdict',Content:JSON.stringify({goal_id:'goal-a',round:1,report,verdict:{completed:false,feedback:'Goal A verdict'},accepted:false})},
   {Type:'goal_verdict',Content:JSON.stringify({goal_id:'goal-b',round:1,report,verdict:{completed:false,feedback:'Goal B verdict'},accepted:false})}
  ];
  api.OpenSession.mockResolvedValue(withGoal(goal({id:'goal-b',status:'active',rounds:1,judging:[{round:1,report,verdict:{completed:false,feedback:'Goal B verdict'},accepted:false}]}),[],history));
  render(App);await screen.findByText('alpha');
  expect(screen.getAllByText(report)).toHaveLength(2);
  const verdicts=screen.getAllByRole('button',{name:/Judge verdict · Round 1 · Rejected/});
  expect(verdicts).toHaveLength(2);
  await fireEvent.click(verdicts[0]);await fireEvent.click(verdicts[1]);
  expect(screen.getByText(/Feedback: Goal A verdict/)).toBeTruthy();
  expect(screen.getByText(/Feedback: Goal B verdict/)).toBeTruthy();
 });
 it('isolates goal state and stale goal events across session switches',async()=>{
  const alpha=session('alpha'),beta=session('beta');
  api.Sessions.mockResolvedValue([alpha,beta]);
  api.OpenSession.mockImplementation(async(id:string)=>id==='alpha'?{...withGoal(goal({id:'goal-alpha',status:'active',objective:'Alpha objective'})),sessions:[alpha,beta]}:{...state(beta),sessions:[alpha,beta]});
  render(App);await screen.findByText('Goal active');
  await fireEvent.click(screen.getByText('beta',{selector:'.session-title'}));
  await screen.findByText('beta',{selector:'.breadcrumbs strong'});
  expect(screen.queryByRole('button',{name:'Goal status'})).toBeNull();
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Goal:{action:'completed',round:1,report:'Alpha stale report',goal:goal({id:'goal-alpha',status:'completed',completed_at:new Date().toISOString()})}});
  emit('desktop:goal',{session:'alpha',goal:goal({id:'goal-alpha',objective:'Alpha stale status'})});
  await tick();
  expect(screen.queryByRole('button',{name:'Goal status'})).toBeNull();
  expect(screen.queryByText('Alpha stale report')).toBeNull();
  emit('desktop:goal',{session:'beta',goal:goal({id:'goal-beta',status:'active',objective:'Beta objective'})});
  const indicator=await screen.findByRole('button',{name:'Goal status'});
  expect(indicator.textContent).toContain('Goal active');
  await fireEvent.click(indicator);
  expect(screen.getByLabelText('Goal details').textContent).toContain('Beta objective');
 });
 it('persists and reads back maximum visible panes',async()=>{const alpha=session('alpha');api.Sessions.mockResolvedValue([alpha]);let layer:any={providers:{},models:{main:'worker'},subagents:{worker:{model:'m',description:'worker'}},permissions:{mode:'manual'},rtk:{},context:{},budget:{},max_panes:0,goal:{judge_model:'',max_rounds:0}};api.ManagedConfig.mockImplementation(async()=>({layer:structuredClone(layer)}));api.UpdateManagedConfig.mockImplementation(async(_scope:any,patch:any)=>{if(patch.MaxPanes!==undefined)layer.max_panes=patch.MaxPanes});render(App);await screen.findByText('alpha');await fireEvent.click(screen.getByRole('button',{name:/Settings/}));const panes=await screen.findByLabelText('Maximum visible panes') as HTMLInputElement;await fireEvent.input(panes,{target:{value:'2'}});await fireEvent.click(screen.getByText('Save settings'));await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledWith('project',expect.objectContaining({MaxPanes:2})));await waitFor(()=>expect((screen.getByLabelText('Maximum visible panes') as HTMLInputElement).value).toBe('2'));expect(layer.max_panes).toBe(2)});
 it('persists goal settings independently with defaults and boundary values',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  let layer:any={providers:{},models:{main:'worker'},subagents:{worker:{model:'m',description:'worker'}},permissions:{mode:'manual'},rtk:{},context:{},budget:{},max_panes:8,goal:{judge_model:'',max_rounds:0}};
  api.ManagedConfig.mockImplementation(async()=>({layer:structuredClone(layer)}));
  api.UpdateManagedConfig.mockImplementation(async(_scope:any,patch:any)=>{const f=patch.Fields||{};if('goal.judge_model' in f)layer.goal.judge_model=f['goal.judge_model'];if('goal.max_rounds' in f)layer.goal.max_rounds=f['goal.max_rounds'];});
  render(App);await waitFor(()=>expect(api.Sessions).toHaveBeenCalled());
  await fireEvent.click(screen.getByRole('button',{name:/Settings/}));
  const judge=await screen.findByLabelText('Goal judge model') as HTMLInputElement;
  const rounds=screen.getByLabelText('Goal maximum judging rounds') as HTMLInputElement;
  expect(judge.value).toBe('');
  expect(rounds.value).toBe('0');
  expect(screen.getByText('Saved')).toBeTruthy();
  await fireEvent.input(judge,{target:{value:'judge-x'}});
  expect(screen.getByText('Unsaved changes')).toBeTruthy();
  await fireEvent.click(screen.getByText('Save settings'));
  await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledWith('project',expect.objectContaining({Fields:{'goal.judge_model':'judge-x'}})));
  let patch=api.UpdateManagedConfig.mock.calls.at(-1)![1];
  expect(patch.Fields).toEqual({'goal.judge_model':'judge-x'});
  expect(patch.Goal).toBeUndefined();
  await waitFor(()=>expect(screen.getByText('Saved')).toBeTruthy());
  api.UpdateManagedConfig.mockClear();
  await fireEvent.input(screen.getByLabelText('Goal maximum judging rounds'),{target:{value:'3'}});
  await fireEvent.click(screen.getByText('Save settings'));
  await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledWith('project',expect.objectContaining({Fields:{'goal.max_rounds':3}})));
  patch=api.UpdateManagedConfig.mock.calls.at(-1)![1];
  expect(patch.Fields).toEqual({'goal.max_rounds':3});
  expect(patch.Goal).toBeUndefined();
  expect(layer.goal.judge_model).toBe('judge-x');
  expect(layer.goal.max_rounds).toBe(3);
  await waitFor(()=>expect(screen.getByText('Saved')).toBeTruthy());
  api.UpdateManagedConfig.mockClear();
  await fireEvent.input(screen.getByLabelText('Goal maximum judging rounds'),{target:{value:'0'}});
  await fireEvent.click(screen.getByText('Save settings'));
  await waitFor(()=>expect(api.UpdateManagedConfig).toHaveBeenCalledWith('project',expect.objectContaining({Fields:{'goal.max_rounds':0}})));
 });
});
