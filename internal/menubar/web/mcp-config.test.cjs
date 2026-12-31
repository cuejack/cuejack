// Settings shows the MCP configuration the CLI prints and copies it through the bridge:
// node mcp-config.test.cjs MODEL YES NO, where YES and NO are the native answers
// (menubar.CopyAnswer) to a pasteboard write that succeeded and one that failed.
// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function all(){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(root);return nodes;}
const document={activeElement:null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(raw)}}}};
const context=vm.createContext({window,document,console,Map,Set});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);
const model=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));
window.cuejackUpdate(model);
vm.runInContext("tab='settings';settingsPage='agents';render();",context);
const main=document.getElementById('main'),text=()=>main.textContent;
assert.ok(text().includes('Connect another app'));
assert.ok(text().includes(model.mcp.note),'the note');
const shown=()=>all().find(n=>n.tagName==='pre'&&n.dataset.mcpConfig);
const pick=()=>all().find(n=>n.tagName==='select'&&n['aria-label']==='App');
assert.deepEqual(pick().children.map(o=>o.textContent),model.mcp.clients.map(c=>c.name),'a choice for each client');
for(const c of model.mcp.clients){
 const s=pick();s.value=c.client;s.onchange();assert.equal(pick().value,c.client);
 assert.equal(shown().dataset.mcpConfig,c.client);
 assert.equal(shown().textContent,c.text,'the same text as the CLI for '+c.client);
 assert.ok(text().includes('Paste into '+c.where));
 const copy=()=>all().find(n=>n.tagName==='button'&&n.dataset.copy===c.client);
 const before=posted.length;copy().onclick();
 // The bridge message carries exactly the shown text; Go decodes and copies it.
 assert.equal(posted.length,before+1);assert.deepEqual(JSON.parse(posted.at(-1)),{action:'copy',text:shown().textContent});
 console.log('POSTED '+posted.at(-1));
 assert.equal(copy().textContent,'Copy','nothing is shown as copied before the answer');
 vm.runInContext(process.argv[4],context);
 assert.equal(copy().textContent,'Retry Copy','a failed write offers a local retry');
 assert.equal(document.getElementById('error').textContent,'');
 assert.ok(text().includes('Copy failed. Select and copy the configuration'));
 document.getElementById('error').textContent='';
 copy().onclick();vm.runInContext(process.argv[3],context);
 assert.equal(copy()['aria-label'],'Copied','the native answer earns a checkmark');
 assert.equal(document.getElementById('error').textContent,'');
}
// The selection survives a poll.
window.cuejackUpdate(structuredClone(model));
assert.equal(shown().dataset.mcpConfig,model.mcp.clients.at(-1).client);
console.log('PASS: Settings shows each client configuration and the note, posts the shown text to copy, and shows the native answer');
