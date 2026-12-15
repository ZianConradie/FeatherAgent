// This file is generated from desktop.Backend service declarations.
// Existing IDs are retained; the new operations use Wails method IDs registered at build.
import { Call as $Call, CancellablePromise as $CancellablePromise, Create as $Create } from "@wailsio/runtime";
import * as client$0 from "../client/models.js";
import * as gateway$0 from "../gateway/models.js";
import * as $models from "./models.js";
export function Cancel():$CancellablePromise<void>{return $Call.ByID(1808425492)}
export function Close():$CancellablePromise<void>{return $Call.ByID(80959178)}
export function History():$CancellablePromise<client$0.HistoryRecord[]>{return $Call.ByID(925091926).then(($r:any)=>$Create.Array(client$0.HistoryRecord.createFrom)($r))}
export function LoadHistoryPage(offset:number,limit:number):$CancellablePromise<client$0.HistoryPage>{return $Call.ByID(2257090205,offset,limit).then(($r:any)=>client$0.HistoryPage.createFrom($r))}

export function NewSession(dir:string):$CancellablePromise<client$0.Session>{return $Call.ByID(3227518516,dir).then(($r:any)=>client$0.Session.createFrom($r))}
export function OpenSession(id:string):$CancellablePromise<$models.ViewState>{return $Call.ByID(3303626290,id).then(($r:any)=>$models.ViewState.createFrom($r))}
export function PendingInteractions():$CancellablePromise<client$0.Interaction[]>{return $Call.ByID(4150482644).then(($r:any)=>$Create.Array(client$0.Interaction.createFrom)($r))}
export function Respond(id:string,answers:string[]):$CancellablePromise<void>{return $Call.ByID(3320288615,id,answers)}
export function Send(text:string):$CancellablePromise<void>{return $Call.ByID(2956765636,text)}
export function Sessions():$CancellablePromise<client$0.Session[]>{return $Call.ByID(2910238547).then(($r:any)=>$Create.Array(client$0.Session.createFrom)($r))}
export function Usage():$CancellablePromise<any[]>{return $Call.ByID(3936950361)}
export function RenameSession(id:string,title:string):$CancellablePromise<void>{return $Call.ByID(2510357476,id,title)}
export function Config():$CancellablePromise<gateway$0.ConfigView>{return $Call.ByID(2181214792).then(($r:any)=>gateway$0.ConfigView.createFrom($r))}
export function UpdateSessionConfig(model:string|null,effort:string|null,permission:string|null):$CancellablePromise<void>{return $Call.ByID(1922221427,model,effort,permission)}
export function SlashCommands():$CancellablePromise<{name:string;description:string;usage?:string}[]>{return $Call.ByID(1968754281)}
export function RunCommand(command:string):$CancellablePromise<void>{return $Call.ByID(2043131396,command)}

export function ManagedConfig(scope:string):$CancellablePromise<gateway$0.ConfigView>{return $Call.ByID(2924949657,scope).then(($r:any)=>gateway$0.ConfigView.createFrom($r))}
export function UpdateManagedConfig(scope:string,patch:any):$CancellablePromise<void>{return $Call.ByID(3796086754,scope,patch)}
export function ValidateDirectory(path:string):$CancellablePromise<void>{return $Call.ByID(3900414611,path)}
export function PickDirectory():$CancellablePromise<string>{return $Call.ByID(1547119158)}
export function StartPersonalTerminal(cols:number,rows:number):$CancellablePromise<string>{return $Call.ByID(1006956558,cols,rows)}
export function WritePersonalTerminal(id:string,data:string):$CancellablePromise<void>{return $Call.ByID(4060822837,id,data)}
export function ResizePersonalTerminal(id:string,cols:number,rows:number):$CancellablePromise<void>{return $Call.ByID(1864788698,id,cols,rows)}
export function StopPersonalTerminal(id:string):$CancellablePromise<void>{return $Call.ByID(2827978566,id)}
export function SearchAllScopes(query:string,limit:number):$CancellablePromise<any[]>{return $Call.ByID(1580506928,query,limit).then(($r:any)=>$r)}
export function HistoryAroundRecord(sessionID:string,recordID:string,window:number):$CancellablePromise<client$0.HistoryPage>{return $Call.ByID(3400130026,sessionID,recordID,window).then(($r:any)=>client$0.HistoryPage.createFrom($r))}
export function NewestHistoryPage(limit:number):$CancellablePromise<client$0.HistoryPage>{return $Call.ByID(422571003,limit).then(($r:any)=>client$0.HistoryPage.createFrom($r))}

export function LoadHistoryPageBefore(end:number,limit:number):$CancellablePromise<client$0.HistoryPage>{return $Call.ByID(3834333446,end,limit).then(($r:any)=>client$0.HistoryPage.createFrom($r))}
