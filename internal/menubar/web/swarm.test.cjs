// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict'),{withFace,needFor}=require('./test-cards.cjs');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 getAttribute(k){return this[k];}
 focus(){}
 scrollIntoView(){}
 setSelectionRange(){}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
// One page instance: its own DOM, bridge and script; Clock replaces Date (a reload is a second instance).
function page(Clock=Date,timers=null){
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
const tabs={};for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);tabs[tab]=n;}
function all(from=root){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(from);return nodes;}
const document={activeElement:null,body:{classList:{contains:()=>false,toggle(){}}},createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(JSON.parse(raw))}}}};
vm.runInContext(fs.readFileSync(__dirname+'/index.html','utf8').match(/<script>([\s\S]*?)<\/script>/)[1],vm.createContext({window,document,console,Map,Set,Date:Clock,...(timers?{setTimeout:(fn,ms)=>timers.push({fn,ms}),clearTimeout:id=>{timers[id-1].cleared=true;}}:{})}));
return {window,posted,tabs,all};}
// The swarm on Home, its roster, the parent and member pages, and the now strip: node swarm.test.cjs MODELS.
// MODELS holds the swarm canvas and its pages as the Go code shapes them (TestWebSwarm).
const M=JSON.parse(fs.readFileSync(process.argv[2],'utf8')),clone=x=>JSON.parse(JSON.stringify(x));
const {window,posted,tabs,all}=page();
const cls=(n,c)=>String(n.className||'').split(' ').includes(c),find=p=>all().find(p),content=n=>n?.textContent||'';
const rowOf=id=>find(n=>n.dataset.swarm===id),words=n=>all(n).filter(x=>!x.children.length&&content(x)).map(content).join(' ').replace(/\s+/g,' ').trim();
window.cuejackUpdate(clone(M.home));
// One row per swarm: its members are no rows of their own; a sibling task keeps its row.
const swarms=all().filter(n=>cls(n,'swarm'));
assert.deepEqual(swarms.map(n=>n.dataset.swarm),['task_checkout-page','task_search-index','task_readme-pass','task_old-promo','task_pay-form','task_cart-api','task_big-port']);
assert.equal(all().filter(n=>(n.className||'').startsWith('trow')&&/^task_[a-z-]+_\d+$/.test(n.dataset.task)).length,0,'no member row stands alone');
// The hand: the most urgent card first (the owner need lifted), then roster order; at most six, then +N. Each
// card is its state's face; a finalizer's result has the rim (its own drawing).
const hand=id=>rowOf(id).children[0].children.find(n=>cls(n,'hand'));
assert.deepEqual(hand('task_checkout-page').children.map(n=>n.className),['hc needs lifted cj-need','hc live','hc live','hc rest']);
const faces=id=>hand(id).children.filter(n=>cls(n,'hc')).map(n=>n.children[0].dataset.face);
assert.deepEqual(faces('task_checkout-page'),['approval','working','working','resting']);assert.deepEqual(faces('task_pay-form'),['ok','canceled','canceled','canceled']);
assert.deepEqual(faces('task_cart-api').slice(0,1),['fail']);assert.deepEqual(faces('task_readme-pass'),['back']);assert.equal(faces('task_search-index')[0],'ask','the caller decides: blue, before the cards at work');
assert.ok(hand('task_pay-form').children[0].children[0].children.some(n=>n.stroke==='#ec6e4e'&&n['stroke-width']==='1'),'the finalizer\'s result has the brand rim');
assert.equal(hand('task_big-port').children.filter(n=>cls(n,'hc')).length,6);assert.equal(content(hand('task_big-port').children.at(-1)),'+26');
assert.equal(hand('task_checkout-page')['aria-label'],'4 members, 1 need you, 2 working');
// Line 2 counts; while stopping and after the end, only the members.
const meta=id=>content(rowOf(id).children[1]);
assert.equal(meta('task_checkout-page'),'4 members · 2 working');assert.equal(meta('task_readme-pass'),'1 member · none working');
assert.equal(meta('task_old-promo'),'6 members');assert.equal(meta('task_pay-form'),'4 members');
// Line 3: one reason, the most urgent; gold only for the owner's need.
const reason=id=>rowOf(id).children.find(n=>cls(n,'swarm-reason'));
assert.equal(words(reason('task_checkout-page')),'Needs you · checker-2 needs approval Review');assert.ok(cls(reason('task_checkout-page'),'needs'));
assert.equal(reason('task_checkout-page').children.at(-1).className,'pill needs','a gold Review on the folded row');
assert.equal(words(reason('task_search-index')),'checker-1 · Approval · Caller decides');assert.ok(cls(reason('task_search-index'),'t2'),'a caller wait is neutral');
assert.equal(words(reason('task_readme-pass')),'lead has not reported');assert.ok(cls(reason('task_readme-pass'),'caution'));
assert.equal(words(reason('task_old-promo')),'Stopping · checker-1 still running');
assert.equal(words(reason('task_pay-form')),'lead · Succeeded Result');assert.equal(reason('task_pay-form').children.at(-1).className,'pill quiet');
assert.equal(words(reason('task_cart-api')),'lead failed · no report');assert.ok(cls(reason('task_cart-api'),'fail'));
assert.equal(reason('task_big-port'),undefined,'no line 3 when nobody must act');
assert.equal(all().filter(n=>cls(n,'swarm')).flatMap(n=>all(n)).filter(n=>/\bneeds\b/.test(n.className||'')&&!cls(n,'hc')).length,2,'gold only on the owner need: its line, its pill');
// An unknown wait stays neutral: a gray card, no gold, no line 3 of its own.
{const m=clone(M.home),s=m.presentation.repositories[0].workspaces[0].swarms[0];s.members[3].wait='unknown';s.members[3].card=withFace(s.members[3].card,'resting');s.members[3].need=needFor('approval','','','unknown');s.needs=0;window.cuejackUpdate(m);
 assert.deepEqual(hand('task_checkout-page').children.map(n=>n.className),['hc live','hc live','hc rest','hc rest']);assert.equal(words(reason('task_checkout-page')),'checker-2 · Approval','no decider is named');window.cuejackUpdate(clone(M.home));}
// A member's needs card names the member and its swarm.
assert.ok(all().some(n=>cls(n,'t')&&words(n).startsWith('checker-2 · Checkout page')),'the needs card names the member and the swarm');
// A paired Mac's swarm rows act on nothing.
{const q=page(),m=clone(M.home);m.machines=[{machineId:'m_x',name:'Laptop',reachable:true,line:'1 agent',tree:m.presentation,needs:[]}];m.presentation={...m.presentation,repositories:[],other:[],connected:[]};m.needs=[];q.window.cuejackUpdate(m);
 const rows=q.all().filter(n=>cls(n,'swarm'));assert.equal(rows.length,7,'the paired Mac shows its swarms');
 assert.equal(rows.flatMap(r=>q.all(r)).filter(n=>n.tagName==='button'&&!cls(n,'swchev')).length,0,'no action on a paired Mac\'s swarm');}
// The caller's session row counts its swarms.
assert.ok(all().some(n=>cls(n,'activity')&&content(n).includes('caller of 7 swarms')));
// The roster on open: the folded line's Review hides, the member's gold Review shows once; Started by, Details.
find(n=>cls(n,'swchev')).onclick();
const roster=rowOf('task_checkout-page').children.find(n=>cls(n,'roster'));
assert.deepEqual(all(roster).filter(n=>cls(n,'nm')).map(content),['lead','builder','checker-1','checker-2']);
assert.equal(reason('task_checkout-page').children.at(-1).className,'wrap','the folded Review hides');
assert.equal(all().filter(n=>n.tagName==='button'&&content(n)==='Review'&&cls(n,'needs')).length,1,'one gold Review');
assert.ok(words(roster).includes('Finalizer')&&words(roster).includes('Approval · npm test -- --run checkout'));
assert.ok(words(roster).includes('Started by Intan'));
let n0=posted.length;all(roster).find(n=>content(n)==='Details ›').onclick();assert.deepEqual(posted.slice(n0),[{action:'task',id:'task_checkout-page'}]);
n0=posted.length;all(roster).find(n=>cls(n,'nm')&&content(n)==='checker-2').onclick();assert.deepEqual(posted.slice(n0),[{action:'task',id:'task_checkout-page_3'}],'a member name opens its page');
// More than eight members: the folded line keeps its action.
{const m=clone(M.home),s=m.presentation.repositories[0].workspaces.find(w=>w.swarms?.[0]?.taskId==='task_big-port').swarms[0];s.members[2].wait='owner';s.members[2].card=withFace(s.members[2].card,'approval');s.members[2].need=needFor('approval','apr_x');s.needs=1;window.cuejackUpdate(m);
 find(n=>n.dataset.swarm==='task_big-port').children[0].children.find(n=>cls(n,'swchev')).onclick();
 assert.ok(rowOf('task_big-port').children.find(n=>cls(n,'roster')).children[0].className.includes('scroll'),'beyond eight the roster scrolls');window.cuejackUpdate(clone(M.home));}
// The parent page: Accept only with a report, the one primary; Stop swarm only while it runs.
window.cuejackUpdate({...clone(M.home),detail:M.parent});
let pg=find(n=>cls(n,'swarm-page'));assert.ok(words(pg).startsWith('‹ Home completed Payment form'));
assert.ok(words(pg).includes('Swarm · 4 members · started by Intan'));assert.ok(words(pg).includes('Report · lead'));
assert.deepEqual(all().filter(n=>n.tagName==='button'&&cls(n,'primary')).map(content),['Accept']);
assert.equal(all(pg).filter(n=>content(n)==='Stop swarm').length,0,'no stop after the end');
n0=posted.length;all(pg).find(n=>content(n)==='Accept').onclick();assert.deepEqual(posted.slice(n0),[{action:'accept',id:'task_pay-form',generation:4}]);
window.cuejackUpdate({...clone(M.home),detail:{...M.parent,report:{...M.parent.report,acceptedAt:'2026-12-16T10:00:00Z'}}});pg=find(n=>cls(n,'swarm-page'));
assert.equal(all(pg).filter(n=>content(n)==='Accept').length,0);assert.ok(words(pg).includes('Accepted'));
window.cuejackUpdate({...clone(M.home),detail:M.open});pg=find(n=>cls(n,'swarm-page'));
assert.equal(all(pg).filter(n=>content(n)==='Accept').length,0,'no Accept without a report');
n0=posted.length;all(pg).find(n=>n.tagName==='button'&&content(n)==='Stop swarm').onclick();assert.deepEqual(posted.slice(n0),[{action:'task-stop',id:'task_checkout-page',generation:2}]);
assert.equal(all(pg).filter(n=>n.tagName==='button'&&content(n)==='Review'&&cls(n,'needs')).length,1,'the member that needs the owner, once');
// The member page: back to its parent; its Review.
window.cuejackUpdate({...clone(M.home),detail:M.member});pg=find(n=>cls(n,'task-page'));
assert.ok(words(pg).includes('Member of Checkout page'));
n0=posted.length;all(pg).find(n=>n.tagName==='button'&&content(n)==='‹ Checkout page').onclick();assert.deepEqual(posted.slice(n0),[{action:'task',id:'task_checkout-page'}]);
assert.ok(all(pg).some(n=>n.tagName==='button'&&content(n)==='Review'&&cls(n,'needs')));
// The now strip: working executors, done today and today's tokens of the counted sources.
window.cuejackUpdate(clone(M.home));
assert.equal(words(document_now()),'25 working 11 done today 1.6M tokens');
function document_now(){return find(n=>n.id==='now');}
{const q=page(),m=clone(M.home);m.tokens=null;q.window.cuejackUpdate(m);const now=q.all().find(n=>n.id==='now'),w=q.all(now).filter(x=>!x.children.length&&content(x)).map(content).join(' ').replace(/\s+/g,' ').trim();assert.equal(w,'25 working 11 done today','a new page: no tokens figure before a read');}
// Opening the popover asks for today's tokens on Home too.
n0=posted.length;window.cuejackShown(true);assert.ok(posted.slice(n0).some(x=>x.action==='tokens'),'tokens asked on open');
// Real ledgers' statuses (TestOwnerSwarmStatuses), shaped by the Go code: each case the review found.
{const R=M.real,fresh=name=>{const q=page();q.window.cuejackUpdate(clone(R[name]));return q;};
 const rowsOf=q=>q.all().filter(n=>cls(n,'swarm')),names=q=>q.all().filter(n=>cls(n,'agent-name')).map(content),gold=q=>q.all().filter(n=>n.tagName==='button'&&cls(n,'needs')).length;
 const wordsIn=(q,n)=>q.all(n).filter(x=>!x.children.length&&content(x)).map(content).join(' ').replace(/\s+/g,' ').trim();
 // A swarm in a repository directory with no worktree, and one in a Lobby directory: one row each, its members no rows.
 for(const name of ['directory','lobby']){const q=fresh(name),rows=rowsOf(q);assert.equal(rows.length,1,name+': one swarm row');
  assert.ok(cls(rows[0].parentNode,'swarm-card'),name+': its own card');assert.deepEqual(names(q).filter(n=>/^fake|integrator|modeler/.test(n)),[],name+': no member row');}
 // A swarm in a directory outside every repository is under its caller's row in the project, as its single tasks are cards there.
 {const q=fresh('folders'),row=rowsOf(q);assert.equal(row.length,1);const sec=row[0].parentNode.parentNode;assert.ok(cls(sec,'project'),'in the project');
  assert.ok(cls(sec.children[sec.children.indexOf(row[0].parentNode)-1],'agent'),'under its caller');assert.equal(sec.children.filter(n=>cls(n,'bcard')&&!cls(n,'swarm-card')).length,4);
  assert.ok(!q.all().some(n=>content(n)==='LOBBY'),'no Lobby');}
 // The caller in the Lobby carries its members as planets.
 {const q=fresh('directory'),orbit=q.all().find(n=>/^orbit/.test(n.className||''));assert.ok(orbit&&/^3 executors/.test(orbit['aria-label']),'the caller\'s orbit has the members: '+orbit?.['aria-label']);
  assert.ok(q.all().some(n=>cls(n,'activity')&&content(n).includes('caller of 1 swarm')));
  // Line 3: the escalated approval is the owner's; the live caller's is neutral; the turn without a report is a stall.
  const row=rowsOf(q)[0];assert.ok(wordsIn(q,row).includes('Needs you · integrator-2 needs approval'));assert.equal(gold(q),1,'one gold button: the owner\'s need');
  row.children[0].children.find(n=>cls(n,'swchev')).onclick();const roster=rowsOf(q)[0].children.find(n=>cls(n,'roster')),mems=roster.children[0].children;
  const card=i=>mems[i].children[0];assert.deepEqual(mems.map(m=>m.children[1].textContent),['modeler','integrator-1','integrator-2']);
  assert.equal(card(0).dataset.st,'caller');assert.equal(card(1).dataset.st,'stall');assert.equal(card(2).dataset.st,'needs');
  assert.ok(wordsIn(q,mems[1]).includes('has not reported'),'the stall is told');
  assert.ok(mems.every(m=>!/undefined/.test(m.children[0]['aria-label'])),'every card state is spoken: '+mems.map(m=>m.children[0]['aria-label']));
  assert.ok(mems[0].children.at(-1).tagName!=='button'||cls(mems[0].children.at(-1),'quiet'),'the caller\'s request is quiet');}
 // A form question the caller decides: neutral everywhere.
 {const q=fresh('form');assert.equal(gold(q),0,'no gold for the caller\'s question');assert.ok(wordsIn(q,rowsOf(q)[0]).includes('Question · Caller decides'));
  assert.equal(q.all().filter(n=>cls(n,'badge')).length,0,'no needs badge');}
 // An approval the owner decides because delivery is held: gold, though its task's own flag says not.
 {const q=fresh('held');assert.ok(wordsIn(q,rowsOf(q)[0]).includes('Needs you · modeler needs approval'));assert.equal(gold(q),1,'the folded Review');}
 // 32 members count once on their branch; the hand shows six and +26.
 {const q=fresh('big'),card=q.all().find(n=>cls(n,'bcard')&&q.all(n).some(x=>cls(x,'swarm')));assert.ok(!wordsIn(q,card).includes('tasks'),'one task, no count');
  assert.equal(content(q.all(card).find(n=>cls(n,'hand')).children.at(-1)),'+26');}
 // Published: the finalizer's report; accepted: the row is gone and the day counts it once.
 {const q=fresh('published');assert.ok(wordsIn(q,rowsOf(q)[0]).includes('integrator-1 · Succeeded'));
  q.window.cuejackUpdate(clone(R.accepted));assert.equal(rowsOf(q).length,0,'the accepted swarm leaves');assert.ok(wordsIn(q,q.all().find(n=>n.id==='now')).includes('1 done today'));}}
// A published verdict: its word and its sign stand beside the finalizer's card in the row, the roster, the page's
// roster and the page's own link (the list does not know it yet); "Succeeded" stays for a result without one.
for(const [verdict,face,sign] of [['GO','go','ok'],['NOGO','nogo','fail']]){const q=page(),in_=(n,p)=>q.all(n).filter(p),w=n=>in_(n,x=>(!x.children.length||x._text)&&content(x)).map(content).join(' ').replace(/\s+/g,' ').trim();
 const agree=(root,where)=>{assert.ok(!w(root).includes('Succeeded'),where+': no Succeeded beside a '+verdict);const l=in_(root,n=>cls(n,'swarm-reason'))[0];assert.ok(w(l).startsWith('lead · '+verdict),where+': '+w(l));
  assert.ok(sign==='ok'?l.children[0].class==='ok':cls(l,'fail')&&l.children[0].class!=='ok',where+': the sign');
  for(const m of in_(root,n=>cls(n,'mem')).slice(0,1)){assert.equal(m.children[0].children[0].dataset.face,face);assert.ok(in_(m,n=>cls(n,'chip')&&cls(n,face)&&w(n)===verdict).length===1,where+': the roster\'s chip');}};
 q.window.cuejackUpdate(clone(M['home'+verdict]));const row=()=>q.all().find(n=>n.dataset.swarm==='task_pay-form');in_(row(),n=>cls(n,'swchev'))[0].onclick();agree(row(),'row');
 q.window.cuejackUpdate({...clone(M.home),detail:M['parent'+verdict]});const pg=q.all().find(n=>cls(n,'swarm-page'));agree(pg,'page');
 const own=in_(pg,n=>cls(n,'rr')&&cls(n,'this'))[0];assert.equal(own.children[0].dataset.face,face);assert.ok(w(own).endsWith(verdict),'the page\'s link: '+w(own));}
// The parent page on a cached snapshot stands still.
{const q=page(),m=clone(M.home);q.window.cuejackUpdate({...m,detail:M.open});q.window.cuejackUpdate({...clone(M.home),detail:M.open,statusRead:false,stale:true,lastRead:'2026-12-16T10:00:00Z'});
 const pg=q.all().find(n=>cls(n,'swarm-page'));assert.ok(pg,'the parent page stays');assert.equal(q.all(pg).filter(n=>cls(n,'breathe')||cls(n,'cj-need')).length,0,'nothing breathes or hops on a cached snapshot');}
// A page whose later read failed keeps what it showed, says when it was read, and offers no action that needs a current
// state: no Stop, Accept, Review or Resolve. A good read brings them back. A page beside a status that could not be read
// offers none either.
for(const [name,gone] of [['open',['Stop swarm','Review']],['parent',['Accept']],['member',['Stop task','Review']],['uncertain',['Resolve','Stop task']],['reported',['Review']]]){const q=page(),home=clone(M.home),d=M[name],
 acts=()=>q.all(q.all().find(n=>cls(n,'task-page'))).filter(n=>n.tagName==='button').map(content),shown=()=>q.all(q.all().find(n=>cls(n,'task-page'))),line=()=>shown().find(n=>n.dataset.page==='unread');
 q.window.cuejackUpdate({...home,detail:d});const good=acts(),face=shown().find(n=>n.dataset.face).dataset.face;assert.ok(gone.every(x=>good.includes(x))&&!line(),name+': '+good);
 q.window.cuejackUpdate({...clone(home),detail:{...d,unread:true}});assert.ok(!acts().some(x=>gone.includes(x)),name+' not read: '+acts());assert.equal(shown().find(n=>n.dataset.face).dataset.face,face,name+' keeps its card');
 const at=new Date(d.readAt),hm=String(at.getHours()).padStart(2,'0')+':'+String(at.getMinutes()).padStart(2,'0');assert.equal(content(line().children[0]),'Not read · page of '+hm);
 const n=q.posted.length;line().children[1].onclick();assert.deepEqual(q.posted.slice(n),[{action:'task',id:d.taskId}],'Retry reads the page');
 q.window.cuejackUpdate({...clone(home),detail:d});assert.deepEqual(acts(),good,name+' read again');
 q.window.cuejackUpdate({...clone(home),statusRead:false,stale:true,detail:d});assert.ok(!acts().some(x=>gone.includes(x))&&!line(),name+' beside a status not read');}
// A page draws its own read alone: a list that says another state changes neither its words, its card nor its actions.
{const q=page(),m=clone(M.home);for(const r of m.presentation.repositories)for(const w of r.workspaces){w.swarms=[];w.swarmRows=[];}q.window.cuejackUpdate({...m,detail:M.open});
 const pg=q.all().find(n=>cls(n,'swarm-page'));assert.equal(q.all(pg).filter(n=>n.tagName==='button'&&content(n)==='Review'&&cls(n,'needs')).length,1,'the page\'s own request');assert.ok(q.all(pg).some(n=>content(n)==='Approval · npm test -- --run checkout'));}
// A task that reported and still waits for the owner: the report's card on its page, the need as its own gold line.
{const q=page();q.window.cuejackUpdate({...clone(M.home),detail:M.reported});const pg=q.all().find(n=>cls(n,'task-page')),need=q.all(pg).find(n=>n.dataset.need);
 assert.equal(q.all(pg).find(n=>n.dataset.face).dataset.face,'nogo');assert.equal(q.all(need).find(n=>n.dataset.face).dataset.face,'approval');assert.ok(content(need).startsWith('Needs you · Approval · npm test'),content(need));}
// On its own page a request never leads to the page itself: Answer goes to its card on Home, a link's or a form's.
for(const [where,d] of [['open',M.member],['reported',M.reported]])for(const mode of ['url','form']){const q=page(),id=d.taskId,asked={...clone(d),need:needFor('question','q_1','Which one?')};
 const m=clone(M.home);m.needs=[{kind:'question',mode,id:'q_1',taskId:id,summary:'Which one?',url:mode==='url'?'https://example.com':''}];m.status.questions=[{questionId:'q_1',taskId:id,mode}];if(mode==='form')m.questions=[{id:'q_1',taskId:id,message:'Which one?',owner:true,state:'open',controls:[{kind:'text',label:'Name'}]}];q.window.cuejackUpdate({...m,detail:asked});
 const pg=()=>q.all().find(n=>cls(n,'task-page')),answer=q.all(pg()).find(n=>n.tagName==='button'&&content(n)==='Answer');
 assert.ok(answer&&cls(answer,'needs'),where+' '+mode);assert.ok(!content(pg()).includes('phone'),where);
 const n=q.posted.length;answer.onclick();if(mode==='form'){assert.deepEqual(q.posted.slice(n),[{action:'question-open',id:'q_1',value:true}]);continue;}
 assert.deepEqual(q.posted.slice(n),[{action:'dismiss'}]);assert.ok(!pg());assert.equal(q.all().filter(n=>cls(n,'need')&&n.tabIndex===-1).length,1,'the card is the one shown');}
// A Home form never takes the parent page's primary.
{const q=page();q.window.cuejackUpdate(clone(M.home));q.all().find(n=>n.tagName==='button'&&content(n)==='+ New workspace')?.onclick();q.window.cuejackUpdate({...clone(M.home),detail:M.parent});
 assert.deepEqual(q.all().filter(n=>n.tagName==='button'&&cls(n,'primary')).map(content),['Accept']);}
// The member page has its role.
{const q=page();q.window.cuejackUpdate({...clone(M.home),detail:M.member});assert.ok(q.all().some(n=>cls(n,'member-role')&&content(n)==='Review the build against the design'));}
// Tokens show only from a current good read: not after a failed refresh, not while a new read runs.
{const q=page(),m=clone(M.home),strip=()=>q.all().find(n=>n.id==='now').children.map(content).join(' ');q.window.cuejackUpdate(m);assert.ok(strip().includes('1.6M'));
 q.window.cuejackUpdate({...m,tokens:{...m.tokens,failed:true}});assert.ok(!strip().includes('1.6M'),'a failed refresh hides the figure');
 const r=page();r.window.cuejackUpdate(m);r.window.cuejackShown(true);assert.ok(!r.all().find(n=>n.id==='now').children.map(content).join(' ').includes('1.6M'),'a read in flight: not current');}
console.log('PASS: swarm row, roster, parent and member pages, now strip');
