// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.selectionStart=0;this.selectionEnd=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 get firstChild(){return this.children[0];}
 setAttribute(k,v){this[k]=v;}
 focus(){document.activeElement=this;}
 setSelectionRange(a,b){this.selectionStart=a;this.selectionEnd=b;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function content(n){return n.textContent||'';}
function all(){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(root);return nodes;}
const document={activeElement:null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const messages=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>messages.push(JSON.parse(raw))}}}};
const context=vm.createContext({window,document,console,Map,Set});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);
let model={online:true,statusRead:true,status:{repositories:[],usage:[]},settings:{revision:1},needs:[],detail:{taskId:'task_x',state:'pending · uncertain',reason:'owner-resolution',need:{kind:'resolve',for:'owner',word:'Status unknown',id:'task_x',action:'Resolve'},generation:2}};
window.cuejackUpdate(model);
const field=key=>all().find(n=>n.dataset.draft===key || (key==='resolve:task_x:evidence'&&n.tagName==='textarea') || (key==='resolve:task_x:stopped'&&n.type==='checkbox') || (key==='workspace:path'&&n.placeholder==='/absolute/path/to/workspace'));
let reason=field('resolve:task_x:evidence'),check=field('resolve:task_x:stopped');
assert.ok(reason&&check,'resolution controls must be tracked');
reason.value='process 42 exited; checked the receipt';reason.focus();reason.setSelectionRange(7,12);check.checked=true;document.getElementById('main').scrollTop=137;
window.cuejackUpdate(structuredClone(model));
reason=field('resolve:task_x:evidence');check=field('resolve:task_x:stopped');
assert.equal(reason.value,'process 42 exited; checked the receipt');assert.equal(check.checked,true);assert.equal(document.activeElement,reason);assert.equal(reason.selectionStart,7);assert.equal(reason.selectionEnd,12);assert.equal(document.getElementById('main').scrollTop,137);
window.cuejackBusy(true);window.cuejackUpdate(structuredClone(model));assert.equal(field('resolve:task_x:evidence').value,reason.value);assert.equal(document.getElementById('quit').disabled,false);assert.ok(document.getElementById('busy').children.some(n=>n.className==='spinner'));window.cuejackBusy(false);
// The detail page owns the view (and its one primary): Home's workspace form waits behind it with its draft.
const home={...structuredClone(model),detail:null};window.cuejackUpdate(home);vm.runInContext('newWorkspace()',context);
let path=field('workspace:path');path.value='/tmp/a directory';path.focus();path.setSelectionRange(3,6);
window.cuejackUpdate(structuredClone(home));path=field('workspace:path');assert.equal(path.value,'/tmp/a directory');assert.equal(document.activeElement,path);assert.equal(path.selectionStart,3);
vm.runInContext("tab='usage';render();tab='ws';render();",context);assert.equal(field('workspace:path').value,'/tmp/a directory');
window.cuejackUpdate(structuredClone(model));assert.equal(field('resolve:task_x:stopped').checked,true);assert.equal(field('workspace:path'),undefined);
window.cuejackUpdate(structuredClone(home));assert.equal(field('workspace:path').value,'/tmp/a directory','Back keeps the draft');window.cuejackUpdate(structuredClone(model));
model.detail={...model.detail,state:'delivered',need:undefined,report:{summary:'new result'}};window.cuejackUpdate(model);assert.equal(field('resolve:task_x:evidence'),undefined,'completed detail must not keep a stale resolution form');
model.detail={taskId:'task_x',state:'pending · uncertain',reason:'owner-resolution',need:{kind:'resolve',for:'owner',word:'Status unknown',id:'task_x',action:'Resolve'},generation:3};window.cuejackUpdate(model);assert.equal(field('resolve:task_x:evidence').value,'process 42 exited; checked the receipt');
console.log('PASS: actual embedded script preserves evidence, checkbox, workspace form, focus, selection and scroll; busy leaves Quit available; refreshed detail removes stale form');
// Run the roster layout against the same embedded code and synthetic DOM, with unverifiable agents.
const why='Thread is not loaded. It may still run.';
const unknownRow=(handle,label,detail=why)=>({tag:'unverifiable',handle,label,place:'repo · old-run',detail});
model={online:true,agents:2,needs:[],settings:{revision:1},status:{repositories:[]},presentation:{agentCount:'2 agents',repositories:[{path:'/repo/.git',name:'repo',workspaces:[{identity:'w',path:'/repo/old-run',label:'old-run',count:'2 agents',agents:[
 {handle:'codex-cli-aaaaaa',name:'First old run',label:'First old run',kind:'session',status:'unverifiable',why,other:'unverifiable'},
 {handle:'codex-cli-bbbbbb',name:'Second old run',label:'Second old run',kind:'session',status:'unverifiable',why,other:'unverifiable'},
 {handle:'exec-live',label:'Live executor',kind:'executor',status:'working'},
 {handle:'session-idle',label:'Live idle',kind:'session',status:'idle'},
]}]}],other:[unknownRow('codex-cli-aaaaaa','First old run'),unknownRow('codex-cli-bbbbbb','Second old run')]}};
window.cuejackUpdate(model);
let nodes=all();
assert.equal(nodes.filter(n=>n.className==='agent-name'&&(n.textContent==='First old run'||n.textContent==='Second old run')).length,2,'Lobby is flat');
assert.equal(content(document.getElementById('counts')),'2 agents');
assert.ok(!nodes.some(n=>n.className==='activity'&&n.textContent.includes(why)),'observation prose stays out of rows');
assert.ok(!nodes.some(n=>['Hide','Forget'].includes(n.textContent)),'a row in the list has no button');
window.cuejackUpdate(structuredClone(model));assert.equal(all().filter(n=>n.className==='agent-name'&&n.textContent==='First old run').length,1);
model.presentation.repositories[0].workspaces[0].agents.push({handle:'unknown',label:'Unknown executor',kind:'executor',status:'other',other:'lobby'});
model.presentation.other.push(unknownRow('unknown','Unknown executor'));
window.cuejackUpdate(model);
console.log('PASS: flat Lobby, live counts, compact observation');

// Presentation is produced by Go; list rows use it, details keep the raw fields.
model={online:true,agents:1,needs:[],settings:{revision:1},status:{repositories:[],usage:[]},presentation:{agentCount:'1 agent',repositories:[{name:'cuejack',path:'/tmp/cuejack/.git',workspaces:[{label:'silver-birch',title:'silver-birch',path:'/tmp/cuejack/silver-birch',branch:'cuejack/silver-birch',kind:'worktree',count:'1 agent',agents:[{handle:'worker',name:'silver-birch',label:'codex-impl · sol 6.1',model:'gpt-6.1-sol',kind:'executor',status:'working',currentActivity:'Reading web_test.go',tasks:[{taskId:'task_worker',title:'Clean popover',state:'working',activity:{text:'tool: cat internal/menubar/web_test.go'}}]}]}]}]}};
// The limit cards, worded from Go.
model.limits={read:true,asOf:'2026-10-11T15:21:00Z',cards:[{provider:'claude',plan:'Max',source:'from Claude Code · 3 min ago',top:{window:0,line:'week'},windows:[{label:'week',title:'week',text:'91%',fill:91,hot:true,to:100,full:true,note:true,resetLabel:'resets Mon 06:00',aria:'week, 91% used, resets Mon 06:00',time:{bar:true,passed:80,marker:'hot',value:'1d 14h',tip:'resets Mon 06:00'}}]}]};
vm.runInContext("workspaceOpen=false;selected=null;tab='ws'",context);window.cuejackUpdate(model);
assert.equal(content(document.getElementById('counts')),'1 agent');
assert.equal(all().filter(n=>n.textContent==='working').length,1,'state appears once');
assert.ok(all().find(n=>n.textContent==='codex-impl · sol 6.1'));
assert.ok(all().find(n=>n.textContent==='silver-birch · Reading web_test.go'),'the row names its workspace, then what it does');
assert.equal(all().filter(n=>n.textContent==='/tmp/cuejack/silver-birch'||n.textContent==='gpt-6.1-sol'||n.textContent==='cuejack/silver-birch'||n.textContent==='tool: cat internal/menubar/web_test.go').length,0,'raw detail stays out of list');
assert.equal(all().find(n=>n.dataset.project&&content(n).startsWith('cuejack')).title,'/tmp/cuejack/.git');
all().find(n=>n.tagName==='button'&&n.className==='agent-open').onclick();
assert.ok(all().find(n=>n.textContent==='gpt-6.1-sol'),'full model is in detail');
assert.ok(all().find(n=>n.textContent==='cuejack/silver-birch'),'branch is in detail');
assert.ok(all().find(n=>n.textContent==='/tmp/cuejack/silver-birch'),'path is in detail');
window.cuejackUpdate(structuredClone(model));assert.ok(all().find(n=>n.textContent==='gpt-6.1-sol'),'detail selection survives poll');
all().find(n=>n.tagName==='button'&&n.textContent==='‹ Home').onclick();
vm.runInContext("tab='usage';render()",context);
// The Limits card and its page.
assert.ok(all().find(n=>n.dataset.limits==='row'&&content(n).includes('week')&&content(n).includes('91%')));
vm.runInContext("limitsOpen=true;render()",context);
assert.ok(all().find(n=>n.className==='provider-name'&&n.title==='from Claude Code · 3 min ago'));
assert.ok(!all().find(n=>content(n)==='from Claude Code · 3 min ago'),'no caption on a fresh card');
assert.ok(all().find(n=>content(n)==='resets Mon 06:00'));
assert.ok(all().find(n=>n['aria-label']==='Near the limit'));
assert.equal(all().filter(n=>n.textContent==='mod'||n.textContent==='2026-10-11T15:20:48Z'||n.textContent==='2026-10-12T22:00:00Z').length,0);
assert.ok(!all().some(n=>['card summary','big'].includes(n.className)||(n._text||'').startsWith('The tick marks')),'no summary row and no footnote');
console.log('PASS: presentation labels, single states, short activity, row details, singular counts and clean usage captions');

// A shaped zero live count stays empty; it must not fall through to "0 agents".
vm.runInContext("tab='ws'",context);model.presentation.repositories[0].workspaces[0].count='';model.presentation.repositories[0].workspaces[0].agents=[{handle:'old-run',name:'Old run',status:'unverifiable',kind:'session',other:'unverifiable'}];model.presentation.other=[{tag:'unverifiable',handle:'old-run',label:'Old run'}];window.cuejackUpdate(model);
assert.equal(all().filter(n=>n.textContent==='0 agents').length,0);
all().find(n=>n.tagName==='button'&&n.dataset.project).onclick();
assert.ok(all().find(n=>n.className==='agent-name'&&n.textContent==='Old run'),'Lobby stays visible when a project is collapsed');
// Controls are typed observations from the manager, independent of online status/text.
for(const [controls,install,start] of [[undefined,false,false],[{install:false,start:false},false,false],[{install:true,start:false},true,false],[{install:false,start:true},false,true],[{install:true,start:true},true,true]]){
 model.serviceControls=controls;model.service='some manager text';
 for(const online of [true,false]){model.online=online;vm.runInContext("tab='settings';settingsPage='about'",context);window.cuejackUpdate(model);
  assert.equal(all().some(n=>n.tagName==='button'&&n.textContent==='Install'),install);
  assert.equal(all().some(n=>n.tagName==='button'&&n.textContent==='Start'),start);
  assert.ok(all().some(n=>n.tagName==='button'&&n.textContent===(start?'Start':'Restart')),'menubar.R16: Restart remains, or Start in its place');
  vm.runInContext("tab='ws';render()",context);
  assert.equal(all().some(n=>n.tagName==='button'&&n.textContent==='Install'),false,'the list does not duplicate Settings installation controls');
  assert.equal(all().some(n=>n.tagName==='button'&&n.textContent==='Start daemon'),false,'the list does not duplicate Settings daemon controls');
 }
}
console.log('PASS: zero live count stays empty; Settings/offline actions use typed installation and daemon state');
