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
 it('opens a session, submits a turn and renders assistant streaming and tool activity',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);
  render(App); await screen.findByText('alpha');
  const input=screen.getByPlaceholderText('Message FeatherAgent…');
  await fireEvent.input(input,{target:{value:'inspect this'}}); await fireEvent.click(screen.getByText('Send'));
  expect(api.Send).toHaveBeenCalledWith('inspect this');
  emit('desktop:event',{SessionID:'alpha',Sequence:1,Event:{Type:'agent.message.delta',Text:'Streamed reply'}}); await tick();
  expect(screen.getByText('Streamed reply')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:2,Event:{Type:'tool.started',ToolName:'shell'}}); await tick();
  expect(screen.getByText('Running…')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:3,Event:{Type:'tool.completed',ToolName:'shell',Output:'done'}}); await tick();
  expect(screen.getByText('done')).toBeTruthy();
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
  await fireEvent.click(screen.getByText('■ Stop'));expect(api.Cancel).toHaveBeenCalled(); await fireEvent.click(screen.getByLabelText('Refresh sessions')); await tick();
  await fireEvent.click(screen.getByText('beta', { selector: '.session-title' }));await waitFor(()=>expect(screen.getByText('beta', {selector: '.session-title'})).toBeTruthy());
  emit('desktop:event',{SessionID:'alpha',Event:{Type:'agent.message.delta',Text:'STALE'}});await tick();
  expect(screen.queryByText('STALE')).toBeNull();expect(screen.getByText('beta', {selector: '.session-title'})).toBeTruthy();
 });
 it('restores snapshots and ignores duplicate event sequence numbers',async()=>{
  api.Sessions.mockResolvedValue([session('alpha')]);api.OpenSession.mockResolvedValue(state(session('alpha'),[{Role:'assistant',Content:'restored'}]));
  render(App);expect(await screen.findByText('restored')).toBeTruthy();
  emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getByText('restored once')).toBeTruthy(); emit('desktop:event',{SessionID:'alpha',Sequence:44,Event:{Type:'agent.message.delta',Text:' once'}});await tick();
  expect(screen.getAllByText('restored once')).toHaveLength(1);
 });
});
