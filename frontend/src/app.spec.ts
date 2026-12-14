import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

import App from './App.svelte';

const api = vi.hoisted(() => ({
  Sessions: vi.fn(), OpenSession: vi.fn(), NewSession: vi.fn(), Send: vi.fn(), Cancel: vi.fn(),
  Respond: vi.fn(), History: vi.fn(), PendingInteractions: vi.fn(), Close: vi.fn()
}));
const eventRegistry = vi.hoisted(() => new Map());
vi.mock('../bindings/github.com/featheragent/featheragent/internal/desktop/backend', () => api);
vi.mock('@wailsio/runtime', () => ({ Events: { On: (name:string, cb:(e:any)=>void) => { const set=eventRegistry.get(name)||new Set(); set.add(cb); eventRegistry.set(name,set); return ()=>set.delete(cb); } } }));
function emit(name:string,data:any){ for(const cb of eventRegistry.get(name)||[]) cb({data}); }
const session=(ID:string)=>({ID,WorkingDir:'/tmp/'+ID,CreatedAt:new Date(0).toISOString()});
const state=(s:any,messages:any[]=[],active='')=>({connected:true,session:s,sessions:[s],snapshot:{Messages:messages,ActiveTurnID:active},history:[],interactions:[]});

beforeEach(()=>{Element.prototype.scrollIntoView=vi.fn();eventRegistry.clear();api.Sessions.mockResolvedValue([]);api.OpenSession.mockImplementation(async(id:string)=>state(session(id)));api.NewSession.mockResolvedValue(session('new'));api.Send.mockResolvedValue(undefined);api.Cancel.mockResolvedValue(undefined);api.Respond.mockResolvedValue(undefined);api.History.mockResolvedValue([]);api.PendingInteractions.mockResolvedValue([]);api.Close.mockResolvedValue(undefined)});
afterEach(()=>{cleanup();vi.clearAllMocks()});

describe('desktop conversation interactions',()=>{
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

  expect(screen.getByText('First output',{selector:'pre'})).toBeTruthy();
  expect(screen.getByText('Second output',{selector:'pre'})).toBeTruthy();

  toolEvent('process.exit_output','call-a','First output');
  toolEvent('process.completed','call-a');
  toolEvent('tool.completed','call-a','Process finished');

  await tick();

  expect(screen.getByText('First output',{selector:'pre'})).toBeTruthy();
  expect(screen.getByText('Second output',{selector:'pre'})).toBeTruthy();

  toolEvent('tool.output.delta','call-b',' continues');
  await tick();

  expect(screen.getByText('First output',{selector:'pre'})).toBeTruthy();
  expect(screen.getByText('Second output continues',{selector:'pre'})).toBeTruthy();
 });

 it('restores serialized output and todo without resetting pane identity on reconnect snapshots',async()=>{
  const alpha=session('alpha');const tool='[\"turn-restore\",\"call-restore\"]';
  api.Sessions.mockResolvedValue([alpha]);
  api.OpenSession.mockResolvedValue({...state(alpha,[{Role:'assistant',Content:'Persisted'}]),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-restore',TurnID:'turn-restore',ToolName:'terminal',Output:'restored output',At:new Date(1000).toISOString()}]}],snapshot:{Messages:[{Role:'assistant',Content:'Persisted'}],ActiveTurnID:'',Sequence:4,Todo:{items:[{text:'task'}]}}});
  render(App);await screen.findByText('restored output',{selector:'pre'});await screen.findByText(/"text": "task"/);
  emit('desktop:state',{...state(alpha,[{Role:'assistant',Content:'Persisted'}]),history:[{Type:'assistant',ToolResults:[{ToolCallID:'call-restore',TurnID:'turn-restore',ToolName:'terminal',Output:'restored output',At:new Date(1000).toISOString()}]}],snapshot:{Messages:[{Role:'assistant',Content:'Persisted'}],ActiveTurnID:'',Sequence:4,Todo:{items:[{text:'task'}]}}});await tick();
  expect(screen.getAllByText('restored output',{selector:'pre'})).toHaveLength(1);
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
 it('restores snapshots and ignores duplicate event sequence numbers',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);api.OpenSession.mockResolvedValue(state(session('alpha'),[{Role:'assistant',Content:'restored'}]));
  render(App);expect(await screen.findAllByText('restored')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getAllByText('restored once')[0]).toBeTruthy(); emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getAllByText('restored once')).toHaveLength(1);
 });
});
