// The Tokens card and page: node tokens.test.cjs STATES. STATES holds a base model and shaped views from the Go
// code (TestWebTokens). A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 getAttribute(k){return this[k];}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
// One page instance: its own DOM, bridge and script; Clock replaces Date (a reload is a second instance). The clock
// stands unless a check moves it: the page holds an answer back while its spinner shows (200 to 500 ms after the ask), so
// on the real clock a slow run would read that spinner where a check wants the figures.
class Standing extends Date{static now(){return 1794614400000;}}
function page(Clock=Standing,timers=null){
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
const tabs={};for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);tabs[tab]=n;}
function all(from=root){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(from);return nodes;}
const document={activeElement:null,body:{classList:{contains:()=>false,toggle(){}}},createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(JSON.parse(raw))}}}};
vm.runInContext(fs.readFileSync(__dirname+'/index.html','utf8').match(/<script>([\s\S]*?)<\/script>/)[1],vm.createContext({window,document,console,Map,Set,Date:Clock,...(timers?{setTimeout:(fn,ms)=>timers.push({fn,ms}),clearTimeout:id=>{timers[id-1].cleared=true;}}:{})}));
return {window,posted,tabs,all};}
const {window,posted,tabs,all}=page();
const states=JSON.parse(fs.readFileSync(process.argv[2],'utf8')),base=states.base;
let seq=0;
// The controller's answer: the action ends (busy off), then the model with the view of a new attempt.
// It carries the number and the selection of the ask it answers (`asked`, as sent): the latest one, or `of` for an
// older ask.
const asks=(from=posted)=>from.filter(m=>m.action==='tokens');
const answer=(of,from=posted)=>{const {action,seq,...asked}=asks(from).find(m=>m.seq===of)||{};return {seq:of,asked};};
const give=(view,extra={},of=asks().at(-1)?.seq)=>{window.cuejackBusy(false);window.cuejackUpdate(structuredClone({...base,...extra,tokens:view&&{...view,...answer(of),at:'t'+(++seq)}}));};
const find=(pred,from)=>all(from).find(pred),tokens=key=>find(n=>n.dataset.tokens===key),cls=c=>all().filter(n=>n.className===c||String(n.className||'').split(' ').includes(c));
const stale=()=>find(n=>n.id==='main').dataset.stale,reading=()=>!!find(n=>n['aria-label']==='Reading usage');
const press=label=>{const b=find(n=>n.tagName==='button'&&n.textContent===label);assert.ok(b,'a button '+label);assert.equal(b.disabled,false,label+' is enabled');b.onclick();};
// The last message, without the ask's number (checked apart: each ask has a new one).
const last=()=>{const {seq,...m}=posted.at(-1);return m;};
posted.length=0;window.cuejackUpdate(structuredClone(base));
// Before the Usage tab opens, then opening it.
assert.equal(posted.filter(m=>m.action==='tokens').length,0);
tabs.usage.onclick();assert.deepEqual(last(),{action:'tokens',period:'today',by:'model'});
assert.ok(tokens('entry').disabled,'the card does not open before a read');assert.equal(cls('tfig').length,0,'no figure, never a zero');assert.ok(find(n=>n['aria-label']==='Reading usage'));
// The card.
give(states.today);
assert.equal(cls('tfig')[0].textContent,'18.83M');assert.equal(cls('tamt')[0].textContent,'$18.02');assert.ok(tokens('entry').textContent.includes('Estimated API Value'));
assert.ok(!tokens('entry').textContent.includes('7 days'));assert.equal(all(tokens('entry')).filter(n=>n.class==='tslot').length,7,'seven bars in the preview');
assert.equal(cls('tbadge').length,0);assert.equal(find(n=>n['aria-label']==='Machines: All machines'),undefined,'no machine filter without a paired machine');
// A routine poll with the same view draws nothing again and asks nothing.
const n0=posted.length;window.cuejackUpdate(structuredClone({...base,tokens:{...states.today,...answer(asks().at(-1).seq),at:'t'+seq}}));assert.equal(posted.length,n0);
// The page.
tokens('entry').onclick();
assert.equal(tokens('figure').textContent,'18.83M');tokens('figure').onclick();assert.equal(tokens('figure').textContent,'18,826,843');tokens('figure').onclick();assert.equal(tokens('figure').textContent,'18.83M');
assert.deepEqual(cls('tseg')[0].children.map(b=>[b.textContent,b['aria-pressed']]),[['Today','true'],['7 days','false'],['30 days','false'],['Range','false']]);
assert.equal(posted.length,n0,'opening the page and the exact form ask nothing');
// The group rows.
const rows=()=>cls('tgitem');assert.deepEqual(rows().map(r=>r.dataset.group),['claude-opus-5-5','gpt-5.5-codex','claude-fable-5-2']);
const head=r=>r.children[0];assert.equal(head(rows()[0])['aria-expanded'],'false');head(rows()[0]).onclick();
assert.equal(head(rows()[0])['aria-expanded'],'true');assert.deepEqual(all(rows()[0]).filter(n=>n.className==='ct').map(n=>n.textContent),['56,106','115,236','232,046','9,509,353']);assert.equal(posted.length,n0,'a row opens from the model');
// A choice.
press('7 days');assert.deepEqual(last(),{action:'tokens',period:'7d',by:'model'});
assert.equal(find(n=>n.textContent==='7 days'&&n.tagName==='button')['aria-pressed'],'true');assert.equal(stale(),'all','R166: the old figures dim');assert.ok(!reading(),'no Reading over a view');assert.equal(tokens('figure').textContent,'18.83M');
// A second choice while the first action runs waits for its end: one action at a time reaches the worker.
window.cuejackBusy(true);const n1=posted.length;press('Harness');assert.equal(posted.length,n1,'nothing is sent while busy');
window.cuejackBusy(false);assert.deepEqual(last(),{action:'tokens',period:'7d',by:'harness'});assert.equal(posted.length,n1+1);
// A failed read: the last good figures with one quiet line and Retry; the controls show the figures' selection.
give({...states.today,failed:true});
assert.equal(tokens('figure').textContent,'18.83M');assert.ok(tokens('failed').textContent.startsWith('Not read · figures of '));assert.equal(find(n=>n.textContent==='Today'&&n.tagName==='button')['aria-pressed'],'true');
find(n=>n.tagName==='button'&&n.textContent==='Retry',tokens('failed')).onclick();assert.deepEqual(last(),{action:'tokens',period:'7d',by:'harness'},'Retry asks the choice again');
give(states.today);assert.equal(tokens('failed'),undefined);
// Range: two date fields; the default is the 14 days that end today.
press('Range');assert.deepEqual(last(),{action:'tokens',period:'range',by:'model',from:'2026-10-31',to:'2026-11-13'});
// The badge and the line.
give(states.partial);assert.equal(cls('tbadge')[0].textContent,'Partial');assert.equal(cls('tnote')[0].textContent,'No price for gpt-5.6-codex. 1.03M tokens have no amount.');
assert.equal(cls('tgamt np')[0].textContent,'No price');
give(states.today);assert.equal(cls('tbadge').length,0);assert.equal(cls('tnote').length,0);
// The records without a model name, the largest in the second view.
for(const [v,shown] of [[states.unnamed,['claude-opus-5-5','gpt-5.5-codex','Unknown','1 more']],[states.unnamedLargest,['claude-opus-5-5','gpt-5.5-codex','claude-fable-5-2','Unknown']]]){
 give(v);const names=cls('tgname');assert.deepEqual(names.map(n=>n.textContent),shown);
 const u=names.find(n=>n.textContent==='Unknown'),rest=names.find(n=>n.textContent==='1 more');
 assert.equal(u.className,'tgname s q');assert.equal(names[0].className,'tgname');assert.equal(u.parentNode['aria-expanded'],'false');
 if(rest){assert.equal(rest.className,'tgname s q');assert.equal(rest.parentNode['aria-expanded'],undefined);}}
assert.ok(states.unnamedLargest.groups.at(-1).share>states.unnamedLargest.groups[0].share,'the largest group is drawn last');
give(states.today);
// The empty state has no figure and no chart.
give(states.empty);assert.ok(find(n=>n.textContent==='No token records yet'));assert.equal(tokens('figure'),undefined);assert.equal(cls('ttrend').length,0);
// With a paired machine, and a machine without an answer.
give({...states.today,away:[{name:'MacBook Pro',line:'MacBook Pro did not answer',reason:'dial: refused'}]},{machines:[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}],here:'Mac mini'});
assert.equal(tokens('away').textContent,'MacBook Pro did not answer');
find(n=>n['aria-label']==='Machines: All machines').onclick();const items=all().filter(n=>n.role==='menuitemradio');assert.deepEqual(items.map(i=>[i.textContent.replace('✓',''),i['aria-checked']]),[['All machines','true'],['Mac mini','false'],['MacBook Pro','false']]);
items[1].onclick();assert.deepEqual(last(),{action:'tokens',period:'today',by:'model',machine:'this'});
// Back returns to the card; the popover opening on the Usage tab asks again.
give(states.today);find(n=>n.className==='tback').onclick();assert.ok(tokens('entry'));const n2=posted.length;window.cuejackShown(true);assert.equal(posted.length,n2+1);assert.equal(last().action,'tokens');
// Offline: nothing reaches the bridge; the last figures stay.
window.cuejackBusy(false);window.cuejackUpdate(structuredClone({...base,online:false,statusRead:false,stale:true,lastRead:'2026-11-13T06:02:00Z',tokens:{...states.today,...answer(asks().at(-1).seq),at:'t'+seq}}));
const n3=posted.length;tabs.usage.onclick();assert.equal(posted.length,n3);assert.equal(cls('tfig')[0].textContent,'18.83M');
// The view of a replaced ask, for the grouping, the period, the machine, a Range and Retry.
window.cuejackUpdate(structuredClone({...base,machines:[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}],here:'Mac mini'}));
tabs.usage.onclick();give(states.today);tokens('entry').onclick();
assert.equal(new Set(asks().map(m=>m.seq)).size,asks().length,'each ask has its own number');
press('7 days');const older=asks().at(-1).seq;window.cuejackBusy(true);press('Harness');window.cuejackBusy(false);
assert.deepEqual(last(),{action:'tokens',period:'7d',by:'harness'});
const shown=tokens('figure').textContent,replaced=states.week7;assert.notEqual(replaced.figure.compact,shown);
give(replaced,{machines:[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}],here:'Mac mini'},older);
assert.equal(tokens('figure').textContent,shown,'the replaced view is not drawn');
assert.equal(find(n=>n.textContent==='Harness'&&n.tagName==='button')['aria-pressed'],'true','the newer choice stays in the controls');assert.equal(stale(),'all','its read still runs: the old figures are dim');
give({...replaced,failed:true},{machines:[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}],here:'Mac mini'},older);
assert.equal(tokens('failed'),undefined,'the failure of a replaced ask changes nothing');assert.equal(tokens('figure').textContent,shown);assert.equal(stale(),'all');
press('30 days');assert.deepEqual(last(),{action:'tokens',period:'30d',by:'harness'},'the next ask keeps the newer grouping');
// The same for the machine and for a Range: an older view between two asks changes neither.
const mac={machines:[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}],here:'Mac mini'};
give({...states.today,selection:{period:'30d',by:'harness'}},mac);const before=asks().at(-1).seq;
find(n=>n['aria-label']==='Machines: All machines').onclick();all().filter(n=>n.role==='menuitemradio')[2].onclick();assert.deepEqual(last(),{action:'tokens',period:'30d',by:'harness',machine:'m_mbp'});
give({...replaced,selection:{period:'30d',by:'harness'}},mac,before);assert.ok(find(n=>n['aria-label']==='Machines: MacBook Pro'),'the newer machine stays');assert.equal(tokens('figure').textContent,shown,'and the published view');
press('Range');assert.deepEqual(last(),{action:'tokens',period:'range',by:'harness',machine:'m_mbp',from:'2026-10-31',to:'2026-11-13'});const ranged=asks().at(-1).seq;
window.cuejackBusy(false);// the Range action ended; its read still runs
const to=find(n=>n.tagName==='input'&&n['aria-label']==='To');to.value='2026-11-10';to.onchange();assert.deepEqual(last(),{action:'tokens',period:'range',by:'harness',machine:'m_mbp',from:'2026-10-31',to:'2026-11-10'});
give({...replaced,selection:{period:'range',by:'harness',machine:'m_mbp',from:'2026-10-31',to:'2026-11-13'}},mac,ranged);
assert.equal(find(n=>n.tagName==='input'&&n['aria-label']==='To').value,'2026-11-10','the newer date stays');assert.equal(tokens('figure').textContent,shown,'and the published view');press('Model');assert.deepEqual(last(),{action:'tokens',period:'range',by:'model',machine:'m_mbp',from:'2026-10-31',to:'2026-11-10'});
// The ask's own failure ends it: the controls show the selection of the figures, and Retry asks the choice again.
give({...states.today,failed:true},mac);assert.equal(find(n=>n['aria-label']==='Reading usage'),undefined);assert.equal(find(n=>n.textContent==='Today'&&n.tagName==='button')['aria-pressed'],'true');
const failedAsk=asks().at(-1).seq;
find(n=>n.tagName==='button'&&n.textContent==='Retry',tokens('failed')).onclick();assert.deepEqual(last(),{action:'tokens',period:'range',by:'model',machine:'m_mbp',from:'2026-10-31',to:'2026-11-10'});
// Retry is a newer ask: a late answer of the failed ask is not published either.
give(replaced,mac,failedAsk);assert.equal(tokens('figure').textContent,shown);assert.ok(find(n=>n['aria-label']==='Reading usage',tokens('failed')),'Retry still reads: its spinner is in the failed mark');
// The card's machine line.
const awayView={...states.today,away:[{name:'MacBook Pro',line:'MacBook Pro did not answer',reason:'dial: refused'}]};
give(awayView,mac);find(n=>n.className==='tback').onclick();assert.ok(tokens('entry'),'the card');assert.equal(tokens('away')?.textContent,'MacBook Pro did not answer','the card names the machine without an answer');
tokens('entry').onclick();assert.equal(tokens('away')?.textContent,'MacBook Pro did not answer','the page too');
// The card of a failed read keeps its line and the machine line of the last good view.
give({...awayView,failed:true},mac);find(n=>n.className==='tback').onclick();assert.ok(tokens('failed'));assert.ok(tokens('away'));
// The polish. The states are of the polish canvas's record set: counting began on 12 Nov (week, week7);
// two weeks later every day has its average (later).
const svgs=(c,from)=>all(from).filter(n=>n.class===c);
// The preview.
give(states.week,{},asks().at(-1).seq);find(n=>n.className==='tback')?.onclick();
let entry=tokens('entry');assert.equal(svgs('tslot',entry).length,7);assert.equal(svgs('tn',entry).length,4,'four dashed tracks');assert.equal(svgs('tt',entry).length,3);
assert.deepEqual(svgs('tb',entry).map(n=>n.fill+' '+n.opacity),['var(--brand-soft) 0.3','var(--brand-soft) 0.3','var(--brand) 1'],'today is the brand, the other days the light brand, uncounted faded');assert.ok(svgs('tn',entry).every(n=>n.fill==='none'&&n['stroke-dasharray']));assert.equal(svgs('tavg',entry).length,0,'no line in the first week');
assert.ok(svgs('tt',entry).every(n=>n.height==='36'),'every track has the same height');assert.equal(cls('tfig')[0].textContent,'41.26M');
give(states.later);entry=tokens('entry');assert.equal(svgs('tt',entry).length,7);assert.equal(svgs('tn',entry).length,0);assert.equal(svgs('tavg',entry).length,1,'the line with its 7 points');
// The context bars.
give(states.week);tokens('entry').onclick();let chart=cls('ttrend')[0];
assert.deepEqual(svgs('tb',chart).map(n=>n.fill+' '+n.opacity),['var(--brand-soft) 0.3','var(--brand-soft) 0.3','var(--brand) 1']);
assert.deepEqual(all(chart).filter(n=>n.tagName==='text').map(n=>n.textContent),['1.5B','750M','Sun 8','Mon 9','Tue 10','Wed 11','Thu 12','Fri 13','Sat 14'],'the axis and the days are the only text of the chart');
{const tops=svgs('tb',chart).map(n=>118-Number(/V([\d.]+)Q/.exec(n.d)[1])+4),days=states.week.days.slice(4).map(d=>d.tokens);
 assert.ok(Math.abs(tops[0]/tops[1]-days[0]/days[1])<1e-6,'bar heights are in the proportion of the tokens');}
// Days that are not counted, in the first week.
assert.equal(svgs('tstrip',chart).length,1);assert.ok(svgs('tstrip',chart)[0].fill.startsWith('url(#'));assert.equal(tokens('since').textContent,'Counted since 12 Nov');assert.ok(find(n=>n.tagName==='pattern',tokens('since')),'the mark is the key');
assert.equal(cls('tkey').length,0,'no average is named');assert.equal(svgs('tavg',chart).length,0);
svgs('tslot',chart)[0].onmouseenter();assert.deepEqual(cls('trd')[0].children.map(n=>n.textContent),['Sun 8 Nov','—']);
svgs('tslot',chart)[4].onmouseenter();assert.deepEqual(cls('trd')[0].children.map(n=>n.textContent),['Thu 12 Nov','1.39B','$331.17']);
press('7 days');give(states.week7);assert.equal(tokens('figure').textContent,'2.68B','the figure is whole');assert.equal(svgs('tstrip',cls('ttrend')[0]).length,1);assert.equal(tokens('since').textContent,'Counted since 12 Nov');
// A period whose days are all counted has no strip and no line of it.
press('Today');give(states.later);assert.equal(tokens('since'),undefined);assert.equal(svgs('tstrip',cls('ttrend')[0]).length,0);assert.equal(cls('tkey').length,1);
{const slot=svgs('tslot',cls('ttrend')[0])[3],day=states.later.days[3];
 assert.ok(!cls('tkey')[0].hidden,'idle: average key is visible');assert.equal(cls('trd')[0].children.length,0);
 slot.onmouseenter();assert.equal(cls('tkey')[0].hidden,true,'hover: readout takes the key place');assert.deepEqual(cls('trd')[0].children.map(n=>n.textContent),[day.tip,day.compact,day.amount]);
 slot.onmouseleave();assert.equal(cls('tkey')[0].hidden,false,'leave: average key returns');assert.equal(cls('trd')[0].children.length,0);
 slot.onclick();assert.equal(cls('tkey')[0].hidden,true,'click: readout takes the key place');assert.deepEqual(cls('trd')[0].children.map(n=>n.textContent),[day.tip,day.compact,day.amount]);}
// The kinds bar, in the period card and in an opened group row.
give(states.week);assert.equal(cls('tkbar').length,1);assert.equal(svgs('tlens').length,0);assert.ok(!cls('tcard').some(n=>n.textContent.includes('enlarged')));
assert.deepEqual(cls('tkrows')[0].children.filter(n=>n.tagName==='span'&&!n.className).map(n=>n.textContent),['Input','Output','Cache write','Cache read']);
assert.deepEqual(all(cls('tkrows')[0]).filter(n=>n.className==='pc'||n.className==='ct').map(n=>n.textContent),['0.8%','326,418','0.3%','117,052','0.1%','43,981','99%','40,776,129']);
const kind=(key,share)=>({key,name:key,exact:'1',percent:'',share});
give({...states.week,kinds:[kind('in',.0005),kind('out',.0005),kind('cw',0),kind('cr',.999)]});
assert.deepEqual(cls('tkbar')[0].children.map(u=>[u.dataset.kind,u.style.width||'',u.style.flex||'']),[['in','max(2px,calc((100% - 4px)*0.000500))',''],['out','max(2px,calc((100% - 4px)*0.000500))',''],['cr','','1 1 0']]);
give({...states.week,kinds:[kind('in',0),kind('out',0),kind('cw',0),kind('cr',0)]});assert.equal(cls('tkbar')[0].children.length,0,'no token, no segment');
give(states.week);head(rows()[0]).onclick();assert.equal(cls('tkbar').length,2,'an opened group row has one bar too');assert.equal(svgs('tlens').length,0);
// The ask's number is not unique across page instances. Page A starts at T and asks 7 days as T+2;
// the reloaded page B starts at T+1 and asks Today, also as T+2. A's answer reaches B first: the numbers are equal, the
// selections are not, so B does not publish it; B's own answer does.
{const T=1794614400000,clock=t=>class extends Date{static now(){return t;}},show=(p,view,of,from)=>{p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{...view,...answer(of,from),at:'r'+(++seq)}}));};
 const at=(p,pred)=>p.all().find(pred),a=page(clock(T)),b=page(clock(T+1));
 a.window.cuejackUpdate(structuredClone(base));a.tabs.usage.onclick();show(a,states.today,asks(a.posted).at(-1).seq,a.posted);at(a,n=>n.dataset.tokens==='entry').onclick();
 at(a,n=>n.tagName==='button'&&n.textContent==='7 days').onclick();const older=asks(a.posted).at(-1);assert.equal(older.period,'7d');
 b.window.cuejackUpdate(structuredClone(base));b.tabs.usage.onclick();const mine=asks(b.posted).at(-1);assert.equal(mine.seq,older.seq,'the probe repeats the number');
 show(b,{...states.week7,selection:{period:'7d',by:'model'}},older.seq,a.posted);
 assert.equal(at(b,n=>n.dataset.tokens==='entry').disabled,true,'the earlier page\'s answer is not published');assert.ok(at(b,n=>n['aria-label']==='Reading usage'),'Reading stays');
 show(b,states.today,mine.seq,b.posted);assert.equal(at(b,n=>n.dataset.tokens==='entry').disabled,false,'its own answer is');assert.equal(at(b,n=>n['aria-label']==='Reading usage'),undefined);}
// A read over a view: a refresh, another selection, a failed read and a Retry in flight.
{let now=Date.parse('2026-11-13T10:00:30Z');const clock=class extends Date{static now(){return now;}},p=page(clock),at=pred=>p.all().find(pred);
 const reading=()=>!!at(n=>n['aria-label']==='Reading usage'),fig=()=>at(n=>n.className==='tfig')?.textContent,stale=()=>at(n=>n.id==='main').dataset.stale;
 const view=(v,asOf)=>{const ask=asks(p.posted).at(-1);p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{...v,...answer(ask.seq,p.posted),asOf,at:'q'+(++seq)}}));};
 p.window.cuejackUpdate(structuredClone(base));p.tabs.usage.onclick();assert.ok(reading(),'no view: Reading');
 view(states.today,'2026-11-13T10:00:00Z');assert.equal(fig(),'18.83M');assert.ok(!reading());
 const n=p.posted.length;p.window.cuejackShown(true);assert.equal(p.posted.length,n+1,'the popover asks');assert.ok(!reading());assert.equal(stale(),'');assert.equal(fig(),'18.83M','the view stays');
 view({...states.week7,selection:states.today.selection},'2026-11-13T10:00:31Z');assert.equal(fig(),states.week7.today.compact,'its answer replaces the view');assert.ok(!reading());
 p.tabs.usage.onclick();assert.ok(!reading(),'the Usage tab: nothing too');
 view({...states.today,failed:true},'2026-11-13T10:00:31Z');assert.ok(!reading());assert.ok(at(n=>n.dataset.tokens==='failed'),'a failure keeps its mark');
 p.window.cuejackShown(true);assert.ok(at(n=>n.dataset.tokens==='failed'),'the mark stays while the next read runs');assert.equal(stale(),'');
 view(states.today,'2026-11-13T10:00:32Z');assert.ok(!reading());assert.equal(at(n=>n.dataset.tokens==='failed'),undefined);
 now=Date.parse('2026-11-13T10:30:32Z');p.window.cuejackShown(true);assert.ok(!reading(),'a view of half an hour: still nothing');assert.equal(stale(),'');
 view(states.today,'2026-11-13T10:30:32Z');
 at(n=>n.dataset.tokens==='entry').onclick();at(n=>n.tagName==='button'&&n.textContent==='7 days').onclick();assert.ok(!reading());assert.equal(stale(),'all','another selection: the old figures dim');
 view(states.week7,'2026-11-13T10:30:33Z');assert.equal(stale(),'');}
// A changed figure and a changed bar appear at their value: no roll, no growth.
{let now=1e12;const clock=class extends Date{static now(){return now;}},p=page(clock),at=(pred,from)=>p.all(from).find(pred),many=(pred,from)=>p.all(from).filter(pred);
 const view=v=>{const ask=asks(p.posted).at(-1);p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{...v,...answer(ask.seq,p.posted),at:'m'+(++seq)}}));};
 const card=()=>at(n=>n.dataset.tokens==='entry'),fig=()=>at(n=>n.className==='tfig',card()),moving=()=>many(n=>['rd','rv','rw','rxo','rxn'].includes(n.className)||n['data-grow']!==undefined).length;
 const next=(compact,amount,bar)=>{const v=structuredClone(states.today);v.today.compact=compact;v.today.amount=amount;if(bar)v.spark[6].tokens=bar;return v;};
 p.window.cuejackUpdate(structuredClone(base));p.tabs.usage.onclick();view(states.today);assert.equal(fig().textContent,'18.83M');
 p.tabs.usage.onclick();view(next('18.91M','$18.02',states.today.spark[6].tokens/2));
 assert.deepEqual(many(n=>n._text,fig()).map(n=>[n.className,n._text]),[['tfig','18.91M']],'the figure changes in place, one text');assert.equal(moving(),0,'nothing rolls or grows');}
// The Agents card and page, on a page of its own.
{const p=page(),at=(pred,from)=>p.all(from).find(pred),many=(pred,from)=>p.all(from).filter(pred),has=(n,c)=>String(n.className||n.class||'').split(' ').includes(c),by=c=>many(n=>has(n,c));
 const show=view=>{const ask=asks(p.posted).at(-1);p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{...view,...answer(ask.seq,p.posted),at:'d'+(++seq)}}));};
 const card=()=>at(n=>n.dataset.tokens==='delegated'),click=label=>at(n=>n.tagName==='button'&&n.textContent===label).onclick(),fig=()=>at(n=>n.dataset.tokens==='delegated-figure')?.textContent;
 p.window.cuejackUpdate(structuredClone(base));p.tabs.usage.onclick();
 // Before a read, then a view of 7 days.
 assert.ok(card().disabled);assert.ok(!many(n=>has(n,'tfig'),card()).length,'no figure, never a zero');
 show(states['7days']);assert.equal(at(n=>has(n,'tfig'),card()).textContent,'36');assert.equal(at(n=>has(n,'tval'),card()).textContent,'');assert.ok(!card().textContent.includes('needed'),'no owner count');assert.equal(many(n=>n.class==='tslot',card()).length,7);
 assert.ok(p.all().indexOf(at(n=>n.dataset.tokens==='entry'))<p.all().indexOf(card()),'under the Tokens card');
 show(states.workNone);assert.equal(at(n=>has(n,'tfig'),card()).textContent,'0');assert.equal(at(n=>has(n,'tval'),card()).textContent,'No tasks yet');
 show(states.noanswer);assert.equal(at(n=>has(n,'tfig'),card()).textContent,'—');assert.equal(at(n=>has(n,'tval'),card()).textContent,'','usage.R54: no line');
 // The page.
 show(states['7days']);const n0=p.posted.length;card().onclick();assert.equal(p.posted.length,n0);
 assert.deepEqual(by('tseg')[0].children.map(b=>[b.textContent,b['aria-pressed']]),[['Today','false'],['7 days','true'],['30 days','false'],['Range','false']]);
 assert.equal(fig(),'379');assert.equal(by('dunit')[0].textContent,'tasks');assert.equal(by('label')[0].textContent,'Agents · 7 days');
 // The grid of 7 days.
 const d7=states['7days'].delegation,cells=()=>by('dcell'),known=d=>d.hours.rows.flatMap(r=>r.seconds).filter(v=>v!==null).length;
 assert.equal(cells().length,known(d7));assert.ok(known(d7)<7*24,'the hours after now are null');
 {const r=d7.hours.rows[5],h=r.seconds.findIndex(v=>v>360),c=at(n=>n.dataset.cell===r.date+' '+h),v=r.seconds[h];assert.equal(c.fill,`color-mix(in srgb,var(--live) ${Math.max(8,Math.round(v/d7.hours.top*100))}%,var(--chip))`);
  c.onmouseenter();assert.deepEqual(by('trd')[0].children.map(x=>x.textContent),[r.tip+' · '+String(h).padStart(2,'0')+':00',(Math.floor(v/360)/10).toFixed(1)+' agents']);c.onmouseleave();assert.equal(by('trd')[0].children.length,0);
  const z=r.seconds.indexOf(0);if(z>=0){const zc=at(n=>n.dataset.cell===r.date+' '+z);assert.equal(zc.fill,'var(--chip)');zc.onclick();assert.equal(by('trd')[0].children[1].textContent,'No agent');}}
 assert.equal(by('dramp')[0].textContent,'FewerMore');assert.equal(by('dnow').length,0);
 // The words of an hour: never high, and null is not zero.
 {const row=s=>({...states['7days'],delegation:{...d7,hours:{...d7.hours,rows:[{...d7.hours.rows[0],seconds:s},d7.hours.rows[1]]}}}),say=h=>{at(n=>n.dataset.cell===d7.hours.rows[0].date+' '+h).onclick();return by('trd')[0].children[1].textContent;};
  show(row([359,360,3599,3600,7199,0,...Array(18).fill(null)]));assert.deepEqual([0,1,2,3,4,5].map(say),['<0.1 agents','0.1 agents','0.9 agents','1.0 agents','1.9 agents','No agent']);assert.equal(at(n=>n.dataset.cell===d7.hours.rows[0].date+' 6'),undefined,'a null hour draws nothing');show(states['7days']);}
 // The outcomes.
 const leg=()=>by('dleg')[0].children.map(b=>b.textContent);assert.deepEqual(leg(),['Succeeded','Failed','Canceled','Open']);assert.equal(by('dbar')[0].children.length,4);
 assert.equal(by('dbar')[0].children[0].style.flex,'1 1 0');assert.match(by('dbar')[0].children[1].style.width,/^max\(2px,calc\(\(100% - 6px\)\*0\.\d+\)\)$/);
 by('dleg')[0].children[1].onclick();assert.deepEqual(leg(),['Succeeded','Failed'+d7.outcomes[1].exact,'Canceled','Open']);by('dbar')[0].children[1].onclick();assert.deepEqual(leg(),['Succeeded','Failed','Canceled','Open']);
 // The groups by executor profile, then by machine.
 const names=()=>by('tgname').map(n=>n.textContent);assert.deepEqual(names(),d7.profiles.map(g=>g.name));assert.deepEqual(by('tgtok').map(n=>n.textContent),d7.profiles.map(g=>g.exact));assert.equal(by('tgchev').length,0);
 assert.ok(has(at(n=>n.textContent==='Connected sessions'&&has(n,'tgname')),'s'),'a name that is no key is not monospace');
 const n1=p.posted.length;click('Machine');assert.deepEqual(names(),['Mac mini','MacBook Pro']);assert.equal(p.posted.length,n1,'both groupings are in the one view');click('Executor');
 show({...states['7days'],delegation:{...d7,profilesRest:{key:'',name:'3 more',tasks:9,exact:'9',share:.02}}});assert.equal(names().at(-1),'3 more');
 // Today.
 click('Today');const {seq:_s,...ask}=p.posted.at(-1);assert.deepEqual(ask,{action:'tokens',period:'today',by:'model'});show(states.today);const dt=states.today.delegation;
 assert.equal(fig(),'36');assert.equal(many(n=>n.class==='tslot',by('ttrend')[0]).length,24);assert.equal(many(n=>n.class==='tb',by('ttrend')[0]).length,dt.hours.rows[0].seconds.filter(v=>v>0).length);
 assert.equal(by('dnow').length,1);assert.equal(by('dnow')[0].x1,String(dt.hours.now/24*328));assert.equal(by('dramp').length,0);assert.deepEqual(by('tnote').map(n=>n.textContent),[...dt.hours.notes,...dt.notes]);
 show({...states.today,delegation:{...dt,hours:{...dt.hours,now:undefined}}});assert.equal(by('dnow').length,0,'a day that is not today has no mark');
 // 30 days.
 click('30 days');show(states['30days']);const d30=states['30days'].delegation;assert.equal(cells().length,known(d30));assert.equal(cells()[0].height,'5');
 assert.deepEqual(many(n=>n.tagName==='text'&&n['text-anchor']==='end',by('ttrend')[0]).map(n=>n.textContent),d30.days.map(x=>x.label).filter(Boolean));
 // The first week.
 click('7 days');show(states.workWeek);const w=states.workWeek.delegation;assert.equal(by('tstrip').length,w.hours.rows.filter(r=>r.date<w.since.date).length);assert.equal(by('tstrip').length,2);
 assert.equal(at(n=>n.dataset.tokens==='delegated-since').textContent,'Counted since 9 Nov');assert.equal(cells().length,known(w));
 show(states['7days']);assert.equal(at(n=>n.dataset.tokens==='delegated-since'),undefined);
 // No task today, no task at all, and no answer.
 click('Today');show(states.workZero);assert.equal(fig(),'0');assert.equal(by('ttrend').length,1);assert.equal(by('dbar').length+by('tgroups').length,0);
 show(states.workNone);assert.equal(fig(),undefined);assert.ok(by('tnone')[0].textContent.startsWith('No tasks yet.'));assert.equal(by('ttrend').length,0);
 click('7 days');show(states.noanswer);assert.equal(fig(),'—');assert.equal(by('dunit').length+by('ttrend').length+by('dbar').length+by('tgroups').length+by('dramp').length,0);assert.ok(at(n=>n.dataset.tokens==='away'));
 assert.deepEqual(by('tnote').map(n=>n.textContent),states.noanswer.delegation.notes,'the sentence of no answer is drawn');
 at(n=>has(n,'tback')).onclick();assert.equal(at(n=>has(n,'tfig'),card()).textContent,'—');assert.ok(!at(n=>has(n,'tval'),card()).textContent.includes('needed'),'no owner count');card().onclick();show(states.noanswer);
 // Back returns to the two cards; the Usage tab too.
 at(n=>has(n,'tback')).onclick();assert.ok(card()&&at(n=>n.dataset.tokens==='entry'));card().onclick();assert.equal(fig(),'—');p.tabs.usage.onclick();assert.ok(card());}
// The reading spinner: hidden for its first 200 ms, then shown for at least 300 ms, on a controlled clock.
{const T=1_000_000;let t=0;class Clock extends Date{static now(){return T+t;}}
 const spin=p=>p.all().find(n=>n['aria-label']==='Reading usage'),open=()=>{const timers=[],p=page(Clock,timers);t=0;p.window.cuejackUpdate(structuredClone(base));p.tabs.usage.onclick();return {p,timers};};
 const fail=p=>{const {action,seq:q,...asked}=p.posted.filter(m=>m.action==='tokens').at(-1);p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{seq:q,asked,failed:true,at:'f'+t}}));};
 const reply=p=>{const {action,seq:q,...asked}=p.posted.filter(m=>m.action==='tokens').at(-1);p.window.cuejackBusy(false);p.window.cuejackUpdate(structuredClone({...base,tokens:{...states.today,seq:q,asked,at:'s'+t}}));};
 {const {p}=open();assert.equal(spin(p).style,'--sd:200ms','the spinner waits 200 ms before it shows');t=100;reply(p);assert.equal(spin(p),undefined,'a read within 200 ms never shows the spinner');}
 {const {p,timers}=open();t=250;reply(p);assert.ok(spin(p),'a read after the spinner showed keeps it');assert.equal(spin(p).style,'--sd:-50ms','already visible');
  assert.deepEqual(timers.map(x=>x.ms),[250],'until 300 ms after it showed');t=500;timers[0].fn();assert.equal(spin(p),undefined,'then the read shows');}
 {const {p,timers}=open();t=700;reply(p);assert.equal(spin(p),undefined,'a slow read replaces the spinner at once');assert.equal(timers.length,0);}
 // The interval belongs to the view: leaving Usage ends it and its pending render; a later read starts its own.
 {const {p,timers}=open();t=250;reply(p);assert.equal(timers.length,1);p.tabs.ws.onclick();assert.ok(timers[0].cleared,'leaving Usage drops the pending render');}
 {const {p}=open();t=50;p.tabs.ws.onclick();t=500;fail(p);t=1050;p.tabs.usage.onclick();assert.equal(spin(p).style,'--sd:200ms','a read after a return waits its own 200 ms');
  t=1090;reply(p);assert.equal(spin(p),undefined,'a fast read after a return shows no spinner');}
 {const {p}=open();t=50;p.window.cuejackShown(false);t=1050;p.window.cuejackShown(true);assert.equal(spin(p).style,'--sd:200ms','a reopened popover starts a new interval');}}
console.log('PASS: the Tokens card and page; the Agents card and page');
