// The offline rule of the page's actions: node offline-actions.test.cjs MODEL (TestWebOfflineRefusesDaemonActions;
// MODEL is the Go-shaped fixture). A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){},add(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 get firstChild(){return this.children[0];}
 focus(){document.activeElement=this;}
 setSelectionRange(){}
 setAttribute(k,v){this[k]=v;}
 getAttribute(k){return this[k];}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function all(from=root){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(from);return nodes;}
const document={activeElement:null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),querySelector:()=>null,
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(JSON.parse(raw))}}}};
const context=vm.createContext({window,document,console,Map,Set});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);
const model=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));
// Offline with a last good read, one paired Mac, one sync conflict and a This Mac name edit opened before
// the offline update.
if(process.argv[3]==='probe'){
 const peer=model.macs.find(m=>!m.this),conflict=model.conflicts[0];assert.ok(peer&&conflict);
 const m={...model,macs:[model.macs.find(m=>m.this),peer],conflicts:[conflict]};
 vm.runInContext("tab='settings';",context);window.cuejackUpdate({...m,online:true,statusRead:true});
 all().find(n=>n.dataset.name==='this').children.find(c=>c.tagName==='button').onclick();
 window.cuejackUpdate({...m,online:false,statusRead:false,stale:true,lastRead:'2026-10-11T06:02:00Z'});
 const before=posted.length,btn=label=>all().find(n=>n.tagName==='button'&&(n['aria-label']===label||n.textContent===label));
 all().find(n=>n.tagName==='input'&&n.dataset.draft==='rename:name').onkeydown({key:'Enter',keyCode:13});
 vm.runInContext("settingsPage='macs';render();",context);all().find(n=>n.className==='sync-toggle').onclick();
 // A disabled button does not fire; the sync links are pressed anyway, so send itself must refuse them.
 for(const b of [btn('Rename '+peer.name),btn('Use mine for '+conflict.setting),btn('Dismiss '+conflict.setting)]){assert.ok(b);assert.equal(b.disabled,true,b['aria-label']);}
 btn('Use mine for '+conflict.setting).onclick();btn('Dismiss '+conflict.setting).onclick();
 assert.deepEqual(posted.slice(before),[],'offline messages');console.log('PASS: probe');process.exit(0);
}
// The classification. A new action name the page can send fails here until it is put on one list; the local list is
// the page's own (localActions).
const LOCAL=['ready','song','quit','refresh','dismiss','pairing-done','invitation-done','copy','sheet-answer','service-install','service-start','service-restart','notifications','open-pane','theme','start-look','start-run','start-leave','start-open','start-continue'];
const DAEMON=['tokens','approve','question-accept','question-decline','question-answer','question-open','task','relay-key','resolve','task-stop','accept','hide','unhide','workspace-kept','workspace-remove','finished','finished-close','conversation','workspace',
 'table-create','table-join','table-invite','table-seat','table-close','table-leave','keep-activity','setup-check','setup-ask','connect','sync-use-mine','sync-dismiss','connection-decide',
 'grant-scope','grant-revoke','device-revoke','enroll','machine-rename','agent-remove','agent-unhide','nested','keep','open-to-agents','keep-awake','orbit','menubar-motion'];
assert.deepEqual(JSON.parse(vm.runInContext('JSON.stringify([...localActions])',context)).sort(),[...LOCAL].sort(),'the page\'s local list');
// Every action name the page can send, closed over every computed path. The script has one
// bridge-write site, in send. Each send, act, serviceAction and settingSwitch call gives its action as a closed
// expression: string literals joined by ternaries over conditions, or a name defined so in the same statement. The two
// forwarding helpers are the only computed sends, and take their domains from their callers. Anything else fails.
const script=html.match(/<script>([\s\S]*?)<\/script>/)[1];
for(const word of ['postMessage','messageHandlers','webkit'])assert.equal(script.split(word).length-1,1,'one bridge-write site: '+word);
const sendAt=script.indexOf('function send(');assert.ok(script.indexOf('postMessage')>sendAt&&script.indexOf('postMessage')<script.indexOf('\nfunction',sendAt+1),'the bridge write is in send');
function firstArg(at){let depth=0,q=at,inStr=false;for(;;q++){const ch=script[q];if(inStr){if(ch==='\\')q++;else if(ch==="'")inStr=false;continue;}
 if(ch==="'")inStr=true;else if('([{'.includes(ch))depth++;else if(')]}'.includes(ch)){if(depth===0)return script.slice(at,q).trim();depth--;}else if(ch===','&&depth===0)return script.slice(at,q).trim();}}
function enclosing(at){const m=[...script.slice(0,at).matchAll(/function ([A-Za-z]+)\(/g)].at(-1);return m?.[1];}
function closed(expr,at){if(/[+(`]/.test(expr))return null;const t=expr.split(/[?:]/).map(x=>x.trim());
 if(t.length===1&&/^[A-Za-z]\w*$/.test(t[0])){const def=script.slice(Math.max(0,at-400),at).match(new RegExp('(?:let |,)'+t[0]+'=([^,;]+)[,;](?![\\s\\S]*(?:let |,)'+t[0]+'=)'));return def?closed(def[1],at-400):null;}
 if(!/^'[a-z-]+'$/.test(t.at(-1))||!t.every(x=>/^'[a-z-]+'$/.test(x)||/^!?[A-Za-z][\w.]*$/.test(x)))return null;return t.filter(x=>x.startsWith("'")).map(x=>x.slice(1,-1));}
function calls(fn){return [...script.matchAll(new RegExp('(?<![\\w.])'+fn+'\\(','g'))].filter(m=>!script.slice(Math.max(0,m.index-9),m.index).endsWith('function ')).map(m=>{const at=m.index+fn.length+1;return {at,arg:firstArg(at),in:enclosing(at)};});}
function domain(fn){const out=[];for(const c of calls(fn)){const d=closed(c.arg,c.at);assert.ok(d,'cannot classify '+fn+'('+c.arg+') in '+c.in);out.push(...d);}return out;}
const switches=domain('settingSwitch'),verbs=domain('serviceAction');
const forwards={"settingSwitch:action":switches,"serviceAction:action":verbs.map(v=>'service-'+v)};
const names=new Set();
for(const fn of ['send','act'])for(const c of calls(fn)){const f=forwards[c.in+':'+c.arg],d=f||closed(c.arg,c.at);assert.ok(d,'cannot classify '+fn+'('+c.arg+') in '+c.in);d.forEach(n=>names.add(n));}
for(const n of names)assert.ok(LOCAL.includes(n)!==DAEMON.includes(n),'classify the action '+n+' as local or daemon');
for(const n of [...LOCAL,...DAEMON])assert.ok(names.has(n),'an action the page no longer sends: '+n);
// Offline, send refuses every daemon action before the bridge and passes every local one.
window.cuejackUpdate({...model,online:false,statusRead:false,stale:true});
for(const n of DAEMON){const before=posted.length;assert.equal(context.send(n,{}),false,n);assert.equal(posted.length,before,n+' reached the bridge');}
for(const n of LOCAL){const before=posted.length;assert.equal(context.send(n,{}),true,n);assert.equal(posted.at(-1).action,n);assert.equal(posted.length,before+1);}
// Press every control offline, on each page, with a This Mac name editor or a peer rename open from before: no daemon
// action reaches the bridge, and no enabled control even tries one (its control shows disabled from the same rule).
const orig=context.send;let tried=[];context.send=(a,args)=>{tried.push(a);return orig(a,args);};
const online={...model,online:true,statusRead:true};
const pressAll=where=>{for(const n of all()){if(n.disabled)continue;const before=posted.length;tried=[];
  if(n.onclick)n.onclick();else if(n.onchange)n.onchange();else continue;
  const daemon=tried.filter(a=>!LOCAL.includes(a));assert.deepEqual(daemon,[],where+': an enabled control tries '+daemon+' offline: '+(n['aria-label']||n.textContent));
  assert.ok(posted.slice(before).every(m=>LOCAL.includes(m.action)),where+': a daemon action reached the bridge');}};
for(const [where,page,open,draftKey] of [['this Mac name','',()=>all().find(n=>n.dataset.name==='this').children.find(c=>c.tagName==='button').onclick(),'rename:name'],
 ['peer rename','macs',()=>all().find(n=>n.tagName==='button'&&(n['aria-label']||'').startsWith('Rename ')).onclick(),'rename:']]){
 vm.runInContext("tab='settings';settingsPage='"+page+"';renaming='';",context);window.cuejackUpdate(online);open();
 const editor=()=>all().find(n=>n.tagName==='input'&&n.dataset.draft?.startsWith(draftKey));assert.ok(editor(),where+' editor open');editor().value='Draft name';
 const toggle=all().find(n=>n.className==='sync-toggle');if(toggle&&toggle['aria-expanded']==='false')toggle.onclick();
 window.cuejackUpdate({...model,online:false,statusRead:false,stale:true,lastRead:'2026-10-11T06:02:00Z'});
 assert.equal(editor()?.value,'Draft name',where+': the draft stays');
 const before=posted.length;editor().onkeydown({key:'Enter',keyCode:13});assert.equal(posted.length,before,where+': Enter sent offline');assert.equal(editor()?.value,'Draft name',where+': still open with its draft');
 const save=all().find(n=>n.tagName==='button'&&n.textContent==='Save');if(save)assert.equal(save.disabled,true,where+': Save shows disabled');
 for(const label of ['Use mine','Dismiss'])for(const b of all().filter(n=>n.tagName==='button'&&n.textContent===label))assert.equal(b.disabled,true,where+': '+label+' shows disabled');
 pressAll(where);}
for(const [tab,page] of [['ws',''],['usage',''],...['','agents','macs','outside','tasks','look','notify','about'].map(page=>['settings',page])]){vm.runInContext("renaming='';tab='"+tab+"';settingsPage='"+page+"';",context);window.cuejackUpdate({...model,online:false,statusRead:false,stale:true,lastRead:'2026-10-11T06:02:00Z'});pressAll(tab+' '+page);}
console.log('PASS: actions classified; offline, every daemon action is refused at send and its control is disabled');
