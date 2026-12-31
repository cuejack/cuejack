// A harness that the core does not know shows its name, mark and model: node harness.test.cjs PAGE MODEL, where PAGE is
// index.html with the made-up plugin's logo and MODEL what the presentation gives (internal/cli/new_harness_test.go).
// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.classList={toggle(){},add(){},contains(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 replaceChildren(...nodes){this._text='';this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function all(){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(root);return nodes;}
const document={activeElement:null,querySelector:()=>null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:s=>all().filter(n=>s==='button'?n.tagName==='button':s==='[data-tab]'?n.dataset.tab!==undefined:false)};
const window={webkit:{messageHandlers:{cuejack:{postMessage(){}}}},localStorage:{getItem:()=>null,setItem(){}}};
const context=vm.createContext({window,document,console,Map,Set,setTimeout(){}});
vm.runInContext(fs.readFileSync(process.argv[2],'utf8').match(/<script>([\s\S]*?)<\/script>/)[1],context);
const model=JSON.parse(fs.readFileSync(process.argv[3],'utf8')),paths=()=>all().filter(n=>n.tagName==='path').map(n=>n.d);
const marks=()=>all().filter(n=>n.tagName==='div'&&/^(av|av big|lav)$/.test(n.className)).map(n=>n.children[0]?.['aria-label']||n.textContent);
window.cuejackUpdate(model);
assert.ok(marks().includes('Fourth Agent')&&marks().includes('S'),marks().join());
assert.ok(paths().filter(d=>d==='M2 2h20v20z').length>=2,'the mark is on the session and on its executor\'s card');
vm.runInContext("tab='usage';render();",context);
assert.deepEqual(all().filter(n=>n.className==='n').map(n=>n.textContent),['Fourth','stranger']);
assert.deepEqual(marks(),['Fourth Agent','S']);
assert.equal(vm.runInContext("folderWhy({uses:[{why:'Fourth home',harness:'Fourth Agent'}]})",context),'Fourth Agent');
