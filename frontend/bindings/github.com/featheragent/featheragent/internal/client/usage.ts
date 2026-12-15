export class Usage {
 SessionID=''; Category=''; InputTokens=0; OutputTokens=0; CachedTokens=0; ReasoningTokens=0; CostUSD?:number; CostKnown=false; At='';
 static createFrom(source:any={}):Usage{return Object.assign(new Usage(),source)}
}
