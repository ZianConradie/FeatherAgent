import {describe,it,expect} from 'vitest';
import {readFileSync} from 'node:fs';
import {resolve} from 'node:path';
describe('desktop application bundle',()=>{it('contains the conversation workspace, recovery UI, and controls',()=>{const source=readFileSync(resolve(import.meta.dirname,'App.svelte'),'utf8');expect(source).toContain('New session');expect(source).toContain('Message FeatherAgent');expect(source).toContain('desktop:event');expect(source).toContain('desktop:connection');expect(source).toContain('Permission requested');expect(source).toContain('Stop')})});
