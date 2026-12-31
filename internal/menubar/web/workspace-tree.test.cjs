// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {withFace}=require('./test-cards.cjs');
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
 scrollIntoView(){this.scrolled=true;}
 setSelectionRange(a,b){this.selectionStart=a;this.selectionEnd=b;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function content(n){return n.textContent||'';}
function all(){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(root);return nodes;}
const document={activeElement:null,querySelector:selector=>all().find(n=>selector==='[data-group="connected"]'&&n.dataset.group==='connected')||null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const stored=new Map();
const messages=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>messages.push(JSON.parse(raw))}}}};
window.localStorage={getItem:key=>stored.get(key)||null,setItem:(key,value)=>stored.set(key,value)};
const timers=[],context=vm.createContext({window,document,console,Map,Set,setTimeout:(fn,ms)=>timers.push({fn,ms})});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);

const agent=(handle,status,displayState=status)=>({handle,label:handle,status,displayState});
const workspace=(identity,label,extra={})=>({identity,label,path:'/repo/'+label,count:'1 agent',agents:[agent(label+'-agent','idle')],...extra});
let model={online:true,statusRead:true,agents:5,needs:[],settings:{revision:1},status:{},presentation:{agentCount:'5 agents',repositories:[{path:'/repo/.git',name:'repo',workspaces:[
 workspace('main','main',{mainCheckout:true,path:'/repo',agents:[agent('owner','idle'),{...agent('unknown','unverifiable'),other:'unverifiable'}]}),
 workspace('working','working',{child:true,kind:'worktree',title:'A long default task title',branch:'cuejack/working',agents:[agent('worker','working'),agent('reviewer','idle','queued')],count:'2 agents'}),
 workspace('idle','idle',{child:true,kind:'worktree'}),
 workspace('needs','needs',{child:true,kind:'worktree',needsYou:true,agents:[agent('needs-agent','waiting-on-user')]}),
]}],other:[{tag:'unverifiable',handle:'unknown',label:'unknown',place:'repo · main'}]}};
window.cuejackUpdate(model);
// The project headers.
const project=()=>all().find(n=>n.tagName==='button'&&n.dataset.project==='project:/repo/.git');
const shown=label=>all().some(n=>n.className==='agent-name'&&n.textContent===label);
assert.ok(project(),'the project has a header');
assert.equal(project()['aria-expanded'],'true');
assert.ok(project().children.some(n=>n.className==='mch'&&n.textContent==='This Mac'),'the machine is named on the header');
// A worktree without a card (an older tree) keeps its agents as rows.
assert.ok(shown('owner')&&shown('worker')&&shown('reviewer')&&shown('needs-agent')&&shown('idle-agent'));
assert.ok(all().some(n=>n.className==='sr'&&n.textContent==='queued'),'queued agent says its delivery word to VoiceOver');
assert.ok(!all().some(n=>typeof n.className==='string'&&n.className.startsWith('state ')),'no visible state column');
// Lobby rows stay visible independent of the project fold.
assert.ok(shown('unknown'));
project().onclick();assert.equal(shown('owner'),false);assert.equal(shown('worker'),false);assert.ok(shown('unknown'),'the Lobby is not in the project');
assert.equal(vm.runInContext('selected',context),null,'the fold does not select detail');
model.presentation.repositories[0].workspaces.reverse();window.cuejackUpdate(structuredClone(model));
assert.equal(project()['aria-expanded'],'false','the fold survives a poll');
project().onclick();assert.ok(shown('owner'));
// A routine poll over a fresh snapshot, and a poll with a change.
{
 const main=all().find(n=>n.id==='main'),kept=main.children.slice();
 window.cuejackUpdate({...structuredClone(model),lastRead:'2026-11-04T10:00:05Z'});
 assert.ok(main.children.length===kept.length&&main.children.every((n,i)=>n===kept[i]),'a heartbeat replaced the page');
 const changed=structuredClone(model);changed.presentation.repositories[0].workspaces[0].agents[0].displayState='working';
 window.cuejackUpdate(changed);assert.ok(main.children[0]!==kept[0],'a change renders');
}
// An unbound load row and a background row.
{
 const fresh={webkit:window.webkit,localStorage:{getItem:()=>null,setItem(){}}};
 vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],vm.createContext({window:fresh,document,console,Map,Set}));
 const m=structuredClone(model),main=m.presentation.repositories[0].workspaces[0];
 main.agents.push({...agent('codex-load-1','unverifiable'),label:'Codex session',kind:'session',harness:'codex',inert:true,launcher:'cmux',why:"Cuejack learns this Codex session's thread at its next turn."},
  {...agent('back','idle'),kind:'session',tag:'in the background'},
  {...agent('sleepy','idle'),displayState:'asleep',asleep:true,glow:'none'});
 fresh.cuejackUpdate(m);
 const rowOf=label=>all().find(n=>n.className&&n.className.startsWith('agent')&&n.className!=='agent-name'&&n.children.some(c=>c.className&&c.className.startsWith('agent-open')&&content(c).includes(label)));
 const load=rowOf('Codex session'),back=rowOf('back');
 assert.ok(load&&back,'both rows show in their workspace');
 assert.equal(load.children[0].tagName,'div','an inert row opens nothing');
 assert.ok(!load.children.some(n=>n.tagName==='button'),'an inert row offers no Forget');
 const tags=n=>(n.className==='tag'?[n]:[]).concat(...n.children.map(tags));
 assert.equal(tags(load).length,0,'a load has no tag');
 assert.ok(content(load).includes('in cmux')&&!content(load).includes('next turn'),'only the launcher, no why text');
 assert.equal(back.children[0].tagName,'button');assert.ok(content(back).includes('in the background'));
 // An asleep row.
 const sleepy=rowOf('sleepy'),logo=all().find(n=>n.className==='aurora none'&&n.children.some(c=>c.className==='moon'));
 assert.ok(sleepy&&logo,'asleep shows a moon on a logo without glow');
 assert.ok(!all().some(n=>n.className==='tag'&&content(n)==='asleep'),'no asleep tag');
 // The glow classes.
 const m2=structuredClone(m),ag=m2.presentation.repositories[0].workspaces[0].agents;
 ag.push({...agent('gone-one','idle'),glow:'off'},{...agent('busy','working'),glow:'working'});
 fresh.cuejackUpdate(m2);
 assert.ok(rowOf('gone-one').className.includes('dim'),'an off row is dimmed');
 assert.ok(all().some(n=>n.className==='aurora working'),'working glow');
}
// The Aurora: a working avatar's light turns: a
// green-cyan conic light, once in 2.6 s, not the breath; needs you, idle and calm are still rings. Reduce Motion stands
// the light still; a closed popover pauses it, an away row stops it.
{
 const css=html.match(/<style>([\s\S]*?)<\/style>/)[1];
 assert.ok(css.includes('@keyframes breathe{0%,100%{opacity:.45}50%{opacity:1}}'),'one breath');
 const turn=css.match(/\.aurora\.working::before\{([^}]*)\}/);
 assert.ok(turn&&/conic-gradient\(from 0deg,transparent,color-mix\(in srgb,var\(--live\) 95%,transparent\),var\(--glow\),transparent 70%,transparent\)/.test(turn[1]),'the green-cyan light');
 assert.ok(turn[1].includes('animation:aurora-turn 2.6s linear var(--td,0s) infinite')&&!/breathe/.test(turn[1]),'a working light turns and does not breathe');
 assert.ok(css.includes('@keyframes aurora-turn{to{transform:rotate(360deg)}}'),'one full turn');
 assert.ok(/--glow:rgba\(110,200,230,\.7\)/.test(css),'glow is the cyan stop');
 for(const kind of ['needs-you','idle','calm'])assert.ok(!new RegExp(`\\.aurora\\.${kind}::before\\{[^}]*animation`).test(css),kind+' stands still');
 assert.ok(!/au-(spin|pulse|breathe)/.test(css),'no other glow animation');
 const reduced=css.match(/@media\(prefers-reduced-motion:reduce\)\{\.breathe,\.live:not\(\.still\)>\.card-art \.working\{animation:none;opacity:1\}\.aurora\.working::before\{animation:none\}/);
 assert.ok(reduced&&css.indexOf(reduced[0])>css.indexOf(turn[0]),'Reduce Motion stands the light still after it is set');
 assert.ok(css.includes('body:not(.shown) .aurora.working::before,'),'a closed popover pauses it');
 assert.ok(css.includes('.aurora.away::before{animation:none}'),'an away row stops it (and starts on the clock when back)');
}
// A glow's phase comes from its handle and the clock: a render
// at another time continues it.
{
 const ctx=vm.createContext({window:{webkit:window.webkit},document,console,Map,Set});
 vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],ctx);
 const seed=k=>JSON.parse(vm.runInContext('JSON.stringify(glowSeed('+JSON.stringify(k)+'))',ctx));
 assert.deepEqual(seed('claude-cli-000363'),[0.7829424818046391,0.08999363868497312],'stable across runs');
 const tenths=new Set();
 for(let i=0;i<200;i++){const [phase]=seed('agent-'+i);assert.ok(phase>=0&&phase<1);tenths.add(Math.floor(phase*10));}
 assert.equal(tenths.size,10,'phases spread over the whole cycle');
 const m=structuredClone(model);m.presentation.repositories[0].workspaces[0].agents.push({...agent('glowing','working'),glow:'working'});
 const delay=at=>{vm.runInContext('Date.now=()=>'+at,ctx);ctx.window.cuejackUpdate({...m,version:String(at)});const n=[];(function visit(x){if(x.className?.startsWith?.('aurora working'))n.push(x);(x.children||[]).forEach(visit);})(document.getElementById('main'));return +n[0].style.match(/^--td:(-?\d+)ms$/)[1];};
 const d1=delay(1_800_000_000_000),d2=delay(1_800_000_007_300);
 assert.ok(d1<=0&&d1>-2600&&d2<=0&&d2>-2600,'a negative delay inside one turn');
 const at=(t,d)=>(((t-d)%2600)+2600)%2600;
 assert.equal(at(1_800_000_000_000,-d1),at(1_800_000_007_300,-d2),'a refresh keeps the phase');
}
// The orbit: a session's live executors as planets, at
// most eight, needs you first, then working, idle, queued; "+N" for the rest;
// a stale list draws every planet idle and still; the switch hides it.
{
 const ctx=vm.createContext({window:{webkit:window.webkit},document,console,Map,Set});
 vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],ctx);
 const m=structuredClone(model),ws=m.presentation.repositories[0].workspaces[0];
 ws.agents.push({...agent('orch','idle'),kind:'session',glow:'idle'});
 const ex=(h,status,more={})=>({...agent(h,status),kind:'executor',originator:'orch',...more});
 ws.agents.push(ex('q1','idle',{displayState:'queued'}),ex('i1','idle'),ex('w1','working'),ex('n1','waiting-on-user',{needsYou:true}),ex('gone1','stopped'));
 const orbitOf=()=>{const o=[];(function visit(x){if(/^orbit( still)?$/.test(x.className))o.push(x);(x.children||[]).forEach(visit);})(document.getElementById('main'));return o;};
 ctx.window.cuejackUpdate(m);
 let o=orbitOf();assert.equal(o.length,1,'one orbit, on the session that delegated');
 assert.deepEqual(o[0].children.slice(1).map(p=>p.className),['orb-p needs','orb-p live','orb-p rest','orb-p queued'],'order: needs you, working, idle, queued; a stopped executor is no planet');
 assert.equal(o[0]['aria-label'],'4 executors: 1 need you, 1 working, 1 idle, 1 queued');
 for(let i=0;i<7;i++)ws.agents.push(ex('more'+i,'working'));
 ctx.window.cuejackUpdate({...m,version:'many'});o=orbitOf();
 assert.equal(o[0].children.filter(p=>p.className.startsWith('orb-p')).length,8);assert.equal(o[0].children.at(-1).textContent,'+3');
 ctx.window.cuejackUpdate({...m,stale:true,lastRead:'2026-12-16T10:00:00Z',version:'stale'});o=orbitOf();
 assert.ok(o[0].className.includes('still')&&o[0].children.filter(p=>p.className?.startsWith('orb-p')).every(p=>p.className==='orb-p rest'&&p.dataset.h===undefined),'a stale list: every planet idle, with no key to move it');
 ctx.window.cuejackUpdate({...m,settings:{...m.settings,orbit:false},version:'off'});
 assert.equal(orbitOf().length,0,'the switch hides the orbit');
}
{
 // The Connected agents section.
 const gpt={handle:'gpt',label:'ChatGPT',kind:'joined',status:'connected',displayState:'connected',glow:'working',other:'connected'};
 window.cuejackUpdate({online:true,statusRead:true,agents:0,needs:[],settings:{revision:1},status:{},host:'mac-mini',presentation:{agentCount:'0 agents',tables:[],
  repositories:[{name:'No directory',path:'',noDirectory:true,workspaces:[{identity:'i',label:'No directory',agents:[gpt]}]}],other:[],connected:[{...gpt,line:'Delegated a task · 2 min ago'}]}});
 const section=all().find(n=>n['aria-label']==='Connected agents');
 assert.ok(section,'the section shows');
 assert.ok(all().some(n=>n.className==='activity'&&n.textContent==='Delegated a task · 2 min ago'));
 assert.ok(all().some(n=>n.className==='machine'&&n.textContent==='mac-mini'));
 assert.ok(all().some(n=>n['aria-label']==='Connected agent'),'a cloud glyph, not a letter');
 assert.ok(!all().some(n=>n['aria-label']==='Other'),'not in Other');
 assert.ok(!all().some(n=>n.className==='empty'&&n.textContent==='No agents yet'));
 const main=all().find(n=>n.id==='main'),sections=main.children.map(n=>n['aria-label']).filter(Boolean);
 assert.ok(sections.indexOf('Connected agents')<sections.indexOf('Tables'),'before Tables: '+sections);
 all().find(n=>n.tagName==='button'&&n.textContent==='Manage').onclick();
 assert.equal(vm.runInContext('tab',context),'settings');
 assert.ok(all().some(n=>n.dataset.settingsTitle!==undefined&&n.textContent==='Outside agents'),'Settings › Outside agents is open');
 vm.runInContext("tab='ws'",context);
 window.cuejackUpdate({online:true,statusRead:true,agents:0,needs:[],settings:{revision:1},status:{},presentation:{agentCount:'0 agents',tables:[],repositories:[],other:[],connected:[]}});
 assert.ok(!all().some(n=>n['aria-label']==='Connected agents'),'no section without a connected agent');
}
{
 // A local row's ⋯ menu, Remove and Undo, and a paired machine's row.
 const dots={handle:'dots',label:'dots',kind:'joined',status:'connected',displayState:'connected',glow:'idle',other:'connected',line:'Idle · 3 days ago'};
 const update=(connected,hidden,remote)=>window.cuejackUpdate({online:true,statusRead:true,agents:0,needs:[],settings:{revision:1},status:{},host:'mac-mini',
  presentation:{agentCount:'0 agents',tables:[],repositories:[],other:[],connected,connectedHidden:hidden},...(remote||{})});
 messages.length=0;update([dots],0);
 assert.ok(!all().some(n=>n.className==='connected-foot'),'no footer with nothing hidden');
 const more=all().find(n=>n.tagName==='button'&&n.className==='more');
 assert.ok(more&&more['aria-label']==='More for dots'&&more['aria-haspopup']==='menu');
 more.onclick();
 const remove=all().find(n=>n.dataset.connectedAction==='remove'),manage=all().find(n=>n.dataset.connectedAction==='manage');
 assert.ok(remove&&remove.textContent==='Remove from list'&&remove.role==='menuitem');
 assert.equal(manage.textContent,'Open Manage…');
 remove.onclick();
 assert.deepEqual(messages.at(-1),{action:'agent-remove',id:'dots'});
 assert.ok(!all().some(n=>n.dataset.connectedAction),'the menu closes');
 const undoRow=()=>all().find(n=>n.dataset.removed==='dots');
 assert.ok(undoRow()&&undoRow().textContent==='dots hiddenUndo','the row is NAME hidden with Undo: '+undoRow()?.textContent);
 update([],1);
 assert.ok(undoRow(),'the undo row stays after the status leaves the handle out');
 assert.ok(all().some(n=>n.tagName==='button'&&n.textContent==='Manage · 1'),'Manage holds the hidden count');
 const timer=timers.at(-1);assert.equal(timer.ms,4000);timer.fn();
 assert.ok(!undoRow(),'the row collapses after 4 s');
 assert.ok(all().some(n=>n['aria-label']==='Connected agents'),'the section shows for hidden handles alone');
 update([dots],0);all().find(n=>n.className==='more').onclick();all().find(n=>n.dataset.connectedAction==='remove').onclick();
 all().find(n=>n.tagName==='button'&&n.className==='link undo').onclick();
 assert.deepEqual(messages.at(-1),{action:'agent-unhide',id:'dots'});
 assert.ok(!undoRow(),'Undo ends the undo row');
 all().find(n=>n.className==='more').onclick();all().find(n=>n.dataset.connectedAction==='manage').onclick();
 assert.equal(vm.runInContext('tab',context),'settings');vm.runInContext("tab='ws'",context);
 update([],0);
 assert.ok(!all().some(n=>n['aria-label']==='Connected agents'),'no section with nothing to show');
}
console.log('PASS: Home projects, project fold, queued state and stable poll identity');

// Stopped rows.
{
 const fresh={webkit:window.webkit,localStorage:{getItem:()=>null,setItem(){}}};
 const ctx=vm.createContext({window:fresh,document,console,Map,Set});vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],ctx);
 const stop={handle:'raw-stop',kind:'session',harness:'claude',status:'stopped',folded:true,name:'',label:'Claude session',dim:true,glow:'off'};
 const m={online:true,statusRead:true,agents:2,needs:[],settings:{revision:1},status:{},presentation:{repositories:[{name:'repo',path:'/repo',workspaces:[workspace('fold','main',{mainCheckout:true,agents:[stop,{...agent('live','idle'),name:'Live'},{...agent('last','working'),name:'Last'}]})]}],other:[]}};
 const names=()=>all().filter(n=>n.className==='agent-name').map(n=>n.textContent);
 const fold=()=>all().find(n=>n.dataset.stoppedDisclosure);
 fresh.cuejackUpdate(m);assert.deepEqual(names(),['live','last']);assert.equal(fold()['aria-expanded'],'false');
 fold().onclick();assert.deepEqual(names(),['live','last','Claude session']);assert.equal(fold()['aria-expanded'],'true');
 fresh.cuejackUpdate(structuredClone(m));assert.equal(fold()['aria-expanded'],'true');
 m.presentation.repositories[0].workspaces[0].agents[0].status='idle';m.presentation.repositories[0].workspaces[0].agents[0].folded=false;fresh.cuejackUpdate(m);assert.equal(fold(),undefined,'resumed session returns to the live list');
 assert.deepEqual(names(),['Claude session','live','last']);
 assert.equal(vm.runInContext("sessionLabel({kind:'session',name:'Named',label:'Named',handle:'raw',harness:'claude'})",ctx),'Named');
}
{
 // A folded session that is not released: its place is the fold, its words and actions are an unverifiable session's.
 const fresh={webkit:window.webkit,localStorage:{getItem:()=>null,setItem(){}}};
 const ctx=vm.createContext({window:fresh,document,console,Map,Set});vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],ctx);
 const gone={...agent('gone','unverifiable'),kind:'session',folded:true,unheard:{line:'its process is gone'},why:'Its process is gone.'};
 fresh.cuejackUpdate({online:true,statusRead:true,agents:1,needs:[],settings:{revision:1},status:{},presentation:{repositories:[{name:'repo',path:'/repo',workspaces:[workspace('fold','main',{mainCheckout:true,agents:[gone,agent('live','idle')]})]}],other:[]}});
 const names=()=>all().filter(n=>n.className==='agent-name');
 assert.equal(names().length,1);
 all().find(n=>n.dataset.stoppedDisclosure).onclick();
 assert.equal(names().length,2);
 assert.equal(names()[1].title,'Its process is gone.','the row gives its reason');
 assert.ok(!all().some(n=>n.className==='state'&&n.textContent==='stopped'),'it is not called stopped');
 assert.ok(all().some(n=>n.className==='activity'&&n.textContent.includes('its process is gone'))&&!all().some(n=>n['aria-label']==='Observation unavailable'),'it says why, with no sign');
 const sent=messages.length;
 all().filter(n=>n.className==='agent-open').at(-1).onclick();
 assert.equal(vm.runInContext('selected.handle',ctx),'gone');
 assert.ok(!messages.slice(sent).some(m=>m.action==='conversation')&&!all().some(n=>n.className==='history'),'it opens as an unverifiable session, not as an ended one');
}
console.log('PASS: stopped disclosure, stable live order, refresh, resume and unnamed sessions');
// A stopped session's detail shows its tasks as the idle detail does.
{
 const fresh={webkit:window.webkit,localStorage:{getItem:()=>null,setItem(){}}};
 const ctx=vm.createContext({window:fresh,document,console,Map,Set});vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],ctx);
 const task={taskId:'task_held',state:'delivered',title:'Held task'};
 const open=status=>{
  const row={handle:'holder',kind:'session',harness:'claude',status,name:'Holder',label:'Holder',folded:status==='stopped',dim:status==='stopped',tasks:[task]};
  fresh.cuejackUpdate({online:true,statusRead:true,agents:1,needs:[],settings:{revision:1},status:{},conversation:{handle:'holder',tail:true,items:[{id:'1',kind:'agent',text:'Earlier answer'}]},presentation:{repositories:[{name:'repo',path:'/repo',workspaces:[workspace('held','main',{mainCheckout:true,agents:[row]})]}],other:[]}});
  if(status==='stopped')all().find(n=>n.dataset.stoppedDisclosure).onclick();
  all().find(n=>n.className==='agent-open'&&n.textContent.includes('Holder')).onclick();
  return all().some(n=>n.className==='task'&&n.textContent===task.title);
 };
 assert.ok(open('idle'),'the idle detail shows the task');
 vm.runInContext('selected=null',ctx);
 assert.ok(open('stopped'),'the stopped detail shows the task');
 assert.ok(all().some(n=>n.className==='history'),'and keeps the history');
}
console.log('PASS: stopped detail tasks');
assert.equal(vm.runInContext("sessionLabel({kind:'session',name:'raw',handle:'raw',nameSource:'user',harness:'codex'})",context),'raw','an explicit name retains its provenance');

assert.equal(vm.runInContext("typeof currentPlan",context),'undefined');

// A Home row line with lineAt (an open ask), and one without.
{
 const now=1_800_000_000_000,at=m=>new Date(now-m*60000).toISOString();vm.runInContext('Date.now=()=>'+now,context);
 assert.equal(vm.runInContext(`rowLine({line:'Asked',lineAt:'${at(12)}'})`,context),'Asked 12m ago');
 assert.equal(vm.runInContext(`rowLine({line:'Asked',lineAt:'${at(0)}'})`,context),'Asked just now');
 assert.equal(vm.runInContext(`rowLine({line:'Turn ended without a report'})`,context),'Turn ended without a report');
}
// The Now strip opens Usage and counts only current sources; a stale Mac's tasks show still.
{
 const wsOf=(h,rows)=>({identity:'w-'+h,label:'b-'+h,path:'/r/'+h,count:'1 agent',agents:[{...agent(h,'working'),kind:'executor'}],card:{title:'b-'+h,tasks:rows.length,recent:[],rows}});
 const tree=w=>({repositories:[{name:'repo',path:'/repo',workspaces:[w]}],other:[],connected:[]});
 const m={online:true,statusRead:true,agents:1,needs:[],settings:{revision:1},status:{},host:'mac-mini',presentation:{agentCount:'1 agent',...tree(wsOf('here',[{taskId:'t_here',kind:'working',handle:'here',card:withFace({},'working')},{taskId:'t_ask',kind:'working',need:{for:'owner'},handle:'here',card:withFace({},'approval')}]))},
  machines:[{machineId:'m_old',name:'Laptop',stale:true,line:'last seen 5m ago',tree:tree(wsOf('there',[{taskId:'t_there',kind:'working',handle:'there',card:withFace({},'working')},{taskId:'t_need',kind:'working',need:{for:'owner'},handle:'there',card:withFace({},'approval')}]))}]};
 window.cuejackUpdate(m);
 const now=document.getElementById('now'),card=id=>all().find(n=>n.dataset.task===id).children[0].children[0];
 assert.equal(content(now).replace(/\s+/g,' ').trim().split(':')[0].includes('1 working'),true,'the working count is this Mac\'s alone');
 const away=now.children.find(n=>n.class==='away');
 assert.ok(away&&away['aria-label']==='Laptop: not current, not counted','the stale Mac is named as not counted');
 assert.ok(/\bstill\b/.test(card('t_there').className)&&!/breathe/.test(card('t_there').className)&&typeof card('t_there').style!=='string'&&html.includes('.live:not(.still)>.card-art .working{animation:breathe ')&&html.includes('.aurora.still::before{animation:none;opacity:1}'),'a stale Mac\'s working card does not breathe');
 assert.ok(/\bstill\b/.test(card('t_need').className)&&!/cj-need/.test(card('t_need').className),'a stale Mac\'s needs card does not hop');
 assert.ok(!/\bstill\b/.test(card('t_here').className),'this Mac\'s cards move');
 // The hop's phase is the clock's: a later render keeps the same phase, shifted by the time between.
 const D=vm.runInContext('Date',context),realNow=D.now,hd=()=>Number(card('t_ask').style.match(/--hd:(-?\d+)ms/)[1]);
 const variant=n=>{const v=structuredClone(m);v.presentation.agentCount=n+' agent';return v;};
 try{D.now=()=>1_000_000;window.cuejackUpdate(variant(2));const a=hd();D.now=()=>1_000_300;window.cuejackUpdate(variant(3));const b=hd();
  assert.equal(((a-b)%1400+1400)%1400,300,'the hop keeps its phase across renders');}finally{D.now=realNow;}
 // A click on the strip opens Usage and asks for tokens, as the tab does.
 const sent=messages.length;now.onclick();
 assert.ok(messages.slice(sent).some(x=>x.action==='tokens'),'the strip asks for tokens');
 assert.ok(all().some(n=>n['aria-label']==='Reading usage'),'the strip opens Usage');
 // With every source stale, nothing is counted.
 window.cuejackUpdate({...structuredClone(m),stale:true});
 assert.equal(document.getElementById('now').children.length,0,'no current source: no strip rather than a wrong count');
 // A failed status read keeps the whole old model, the paired Macs' trees too: no counts, and nothing moves.
 vm.runInContext("tab='ws';",context);
 const peer=structuredClone(m);peer.machines[0]={...peer.machines[0],stale:false,line:'1 agent'};window.cuejackUpdate(peer);
 assert.ok(content(document.getElementById('now')).includes('2 working'),'a good snapshot counts both Macs');
 window.cuejackUpdate({...structuredClone(peer),statusRead:false,stale:true,lastRead:'2026-12-16T10:00:00Z'});
 assert.equal(document.getElementById('now').children.length,0,'a failed status read: no strip');
 for(const id of ['t_here','t_ask','t_there','t_need'])assert.ok(/\bstill\b/.test(card(id).className)&&!/cj-need/.test(card(id).className),id+' stands still after a failed read');
 // A selected Mac with no tree yet is named as not counted, never left out.
 const fresh=structuredClone(peer);fresh.machines.push({machineId:'m_new',name:'Studio',line:'No read yet'});window.cuejackUpdate(fresh);
 const away2=document.getElementById('now').children.find(n=>n.class==='away');
 assert.ok(content(document.getElementById('now')).includes('2 working')&&away2?.['aria-label']==='Studio: not current, not counted','a Mac with no tree yet is named');
}
