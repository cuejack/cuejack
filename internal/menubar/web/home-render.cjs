// Visual proof of Home: the actual embedded page with the synthetic models TestHomeFixture writes.
// No GUI, daemon, harness or network.
// CUEJACK_HOME_FIXTURE=DIR make test PKGS=./internal/menubar RUN=TestHomeFixture GATE_FRESH=1
// node home-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),{url:pageURL,song}=require('./page.cjs'),auroraBehind=require('./aurora-check.cjs');
const {withFace,needFor}=require('./test-cards.cjs'),clone0=x=>JSON.parse(JSON.stringify(x));
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS DIR');
const {chromium}=require(pw),read=f=>JSON.parse(fs.readFileSync(path.join(dir,f)));
// WCAG AA: small text under the selector against its painted background, through ancestor opacity.
const lowContrast=(p,sel)=>p.evaluate(sel=>{const rgba=c=>{const m=c.match(/[\d.]+/g).map(Number);return {r:m[0],g:m[1],b:m[2],a:m.length>3?m[3]:1};};
 const lum=c=>[c.r,c.g,c.b].map(v=>{v/=255;return v<=0.03928?v/12.92:((v+0.055)/1.055)**2.4;}).reduce((s,v,i)=>s+v*[0.2126,0.7152,0.0722][i],0);
 return [...document.querySelectorAll(sel)].flatMap(r=>[r,...r.querySelectorAll('*')]).filter(n=>[...n.childNodes].some(c=>c.nodeType===3&&c.textContent.trim())&&getComputedStyle(n).display!=='none').flatMap(n=>{
  let bg=null,alpha=1;for(let e=n;e;e=e.parentElement){const st=getComputedStyle(e);alpha*=Number(st.opacity);if(!bg){const b=rgba(st.backgroundColor);if(b.a>0)bg=b;}}bg=bg||rgba(getComputedStyle(document.body).backgroundColor);
  const fg=rgba(getComputedStyle(n).color),a=fg.a*alpha,mix=k=>fg[k]*a+bg[k]*(1-a),[hi,lo]=[lum({r:mix('r'),g:mix('g'),b:mix('b')}),lum(bg)].sort((x,y)=>y-x),ratio=(hi+0.05)/(lo+0.05);
  return ratio<4.5&&a>0?[n.textContent.trim().slice(0,40)+' '+ratio.toFixed(2)]:[];});},sel);
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath});
 try{await Promise.all(['dark','light'].map(async colorScheme=>{
  const c=await browser.newContext({viewport:{width:380,height:980},colorScheme}),p=await c.newPage();
  p.on('pageerror',e=>{throw e});
  // The models' ages are from the fixture's clock: the page runs on it.
  await p.clock.setFixedTime(new Date(read('clock.json').now));
  await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});
  await p.goto(pageURL);
  const home=read('home.json');home.online=true;
  await p.evaluate(m=>window.cuejackUpdate(m),home);
  assert.equal(await p.locator('nav [data-tab="ws"]').innerText(),'Home');
  assert.deepEqual(await p.locator('.proj .proj-name').allTextContents(),['cuejack','storefront']);
  assert.equal(await p.locator('.bcard').count(),7);
  // At 380 px: the long card with 41 tasks, and two cards of one folder title.
  const names=await p.evaluate(()=>[...document.querySelectorAll('.bcard .bname')].map(n=>({t:n.textContent,whole:n.scrollWidth<=n.clientWidth+1})));
  assert.deepEqual(names.filter(n=>!n.whole),[],'a card name is cut: '+JSON.stringify(names));
  assert.ok(names.some(n=>n.t==='c7-odd-tile')&&names.some(n=>n.t==='audit-r4')&&names.some(n=>n.t==='audit-r4-b'),'card names: '+JSON.stringify(names));
  assert.equal(new Set(names.map(n=>n.t)).size,names.length,'two cards share a name: '+JSON.stringify(names));
  const poc=p.locator('.bcard',{hasText:'c7-odd-tile'});
  assert.equal(await poc.locator('.cnt').innerText(),'41 tasks');
  assert.equal(await poc.locator('.chain .card-art').count(),3);
  assert.equal(await poc.locator('.chain').getAttribute('aria-label'),'41 tasks. Last 3: reported, reported, working.');
  // One task has its row's card and no small card; its chain keeps its words.
  {const one=await p.evaluate(()=>[...document.querySelectorAll('.bcard .chain')].filter(c=>/(^|\. )1 task\./.test(c.getAttribute('aria-label'))).map(c=>c.childElementCount));
   assert.ok(one.length>0&&one.every(n=>n===0),'small cards of a branch with one task: '+JSON.stringify(one));
   // A single bad result that has no row keeps its small card: nothing else on Home tells of it.
   for(const [face,row,want] of [['fail',false,1],['nogo',false,1],['ok',false,0],['nogo',true,0]]){const m=JSON.parse(JSON.stringify(home)),c=m.presentation.repositories.flatMap(r=>r.workspaces).map(w=>w.card).find(c=>c&&c.tasks===1&&c.rows?.length);
    c.chain[0].card=withFace(c.chain[0].card,face);if(!row)c.rows=[];await p.evaluate(m=>window.cuejackUpdate(m),m);
    assert.equal(await p.locator('.bcard',{hasText:c.title}).first().locator('.chain .card-art').count(),want,'one task, '+face+(row?' with':' without')+' a row');}
   await p.evaluate(m=>window.cuejackUpdate(m),home);}
  // A NOGO row: its text, its reversed card and the same card in the branch's chain.
  {const m=JSON.parse(JSON.stringify(home)),r=m.presentation.repositories.flatMap(x=>x.workspaces).flatMap(w=>w.card?.rows||[]).find(x=>x.taskId==='task_m5');Object.assign(r,{kind:'reported',verdict:'NOGO',line:'Report ready',card:withFace(r.card,'nogo')});
   await p.evaluate(m=>window.cuejackUpdate(m),m);
   assert.deepEqual(await lowContrast(p,'.trow[data-task="task_m5"]'),[],'the NOGO row');
   for(const at of ['.trow[data-task="task_m5"] .tk.done','.chain'])assert.ok(await p.locator(at+' .card-art[data-face="nogo"]>g[transform^="rotate(180"]').count()>=1,'a reversed NOGO card: '+at);
   await p.evaluate(m=>window.cuejackUpdate(m),home);}
  // The card at rest.
  assert.deepEqual(await p.locator('.bcard.dim .bname').allTextContents(),['audit-r4']);
  // Its name stays readable: WCAG AA for small text on the card's background, through every ancestor's opacity.
  const dimRatio=await p.evaluate(()=>{const n=document.querySelector('.bcard.dim .bname'),rgba=c=>{const m=c.match(/[\d.]+/g).map(Number);return {r:m[0],g:m[1],b:m[2],a:m.length>3?m[3]:1};};
   const lum=c=>[c.r,c.g,c.b].map(v=>{v/=255;return v<=0.03928?v/12.92:((v+0.055)/1.055)**2.4;}).reduce((s,v,i)=>s+v*[0.2126,0.7152,0.0722][i],0);
   let bg=null,alpha=1;for(let e=n;e;e=e.parentElement){const st=getComputedStyle(e);alpha*=Number(st.opacity);if(!bg){const b=rgba(st.backgroundColor);if(b.a>0)bg=b;}}
   const fg=rgba(getComputedStyle(n).color),a=fg.a*alpha,mix=k=>fg[k]*a+bg[k]*(1-a),[hi,lo]=[lum({r:mix('r'),g:mix('g'),b:mix('b')}),lum(bg)].sort((x,y)=>y-x);return (hi+0.05)/(lo+0.05);});
  assert.ok(dimRatio>=4.5,'the dimmed name contrast is '+dimRatio.toFixed(2));
  // A long CJK title and a silent row, and a short title.
  const wide=JSON.parse(JSON.stringify(home)),pocWs=wide.presentation.repositories.flatMap(r=>r.workspaces).find(w=>w.card&&w.card.title==='c7-odd-tile');
  const cjk='审计第三步实验的记录证据与结论是否一致';
  pocWs.card.title=cjk;for(const r of pocWs.card.rows)if(r.clock==='live'){const t=Date.parse(read('clock.json').now);r.clockAt=new Date(t-15*60000).toISOString();r.card.silent.at=new Date(t-5*60000).toISOString();}
  await p.evaluate(m=>window.cuejackUpdate(m),wide);
  const lay=await p.evaluate(t=>[...document.querySelectorAll('.bcard')].map(c=>{const n=c.querySelector('.bname'),g=c.querySelector('.bstat'),r=x=>x.getBoundingClientRect();
   return {t:n.textContent,whole:n.scrollWidth<=n.clientWidth+1,below:r(g).top>=r(n).bottom-1,right:r(g).right<=r(c).right,count:c.querySelectorAll('.cnt').length,dots:c.querySelectorAll('.chain .card-art').length,live:(c.querySelector('.live')||{}).textContent||''};}),cjk);
  const longCard=lay.find(x=>x.t===cjk),short=lay.find(x=>x.t==='audit-r4-b');
  assert.ok(lay.every(x=>x.whole),'a title is cut: '+JSON.stringify(lay));
  assert.ok(longCard.below&&longCard.right&&longCard.count===1&&longCard.dots===3&&/^silent 1[5-9]m$/.test(longCard.live),'the long title moves the group down: '+JSON.stringify(longCard));
  assert.ok(!short.below,'a short title keeps the group on its line: '+JSON.stringify(short));
  await p.screenshot({path:path.join(dir,`menubar-home-cjk-${colorScheme}.png`)});
  await p.evaluate(m=>window.cuejackUpdate(m),home);
  assert.equal(await p.locator('.bcard .round').allTextContents().then(x=>x.join()),'R3');
  assert.match(await p.locator('.live.silent').innerText(),/^silent 1[2-9]m$/);
  assert.equal(await p.locator('.plan-progress,.plan-nodes').count(),0,'no plan on rows');
  await p.screenshot({path:path.join(dir,`menubar-home-${colorScheme}.png`)});
  // A 9-letter nickname and a long status in the 380 px popover.
  const long=JSON.parse(JSON.stringify(home)),longRows=[];
  (function walk(v){if(Array.isArray(v))v.forEach(walk);else if(v&&typeof v==='object'){if(v.taskId&&v.nickname&&'line' in v)longRows.push(v);Object.values(v).forEach(walk);}})(long);
  assert.ok(longRows.length,'the fixture has an executor row');
  Object.assign(longRows[0],{nickname:'Betelgeux',line:'Runs the form tests against both browsers of the form drafts branch, then the full race run'});
  await p.evaluate(m=>window.cuejackUpdate(m),long);
  const box=await p.evaluate(id=>{const row=document.querySelector(`.trow[data-task="${id}"]`),nick=row.querySelector('.tnick'),line=row.querySelector('.tline'),r=x=>x.getBoundingClientRect();
   return {doc:document.documentElement.scrollWidth,main:document.getElementById('main').scrollWidth,mainWidth:document.getElementById('main').clientWidth,rowRight:r(row).right,nickRight:r(nick).right,lineRight:r(line).right,
    nick:nick.textContent,nickWhole:nick.scrollWidth<=nick.clientWidth+1,lineCut:line.scrollWidth>line.clientWidth+1,ellipsis:getComputedStyle(line).textOverflow,lineWidth:line.clientWidth,roles:row.querySelectorAll('.trole,.tmeta').length};},longRows[0].taskId);
  assert.ok(box.doc<=380&&box.main<=box.mainWidth+1&&box.rowRight<=380&&box.lineRight<=box.rowRight+1&&box.nickRight<box.lineRight,'the row stays inside 380 px: '+JSON.stringify(box));
  assert.ok(box.nick==='Betelgeux'&&box.nickWhole,'the nickname is whole: '+JSON.stringify(box));
  assert.ok(box.lineCut&&box.ellipsis==='ellipsis'&&box.lineWidth>40,'the status is cut with an ellipsis: '+JSON.stringify(box));
  assert.equal(box.roles,0,'no role or elapsed on a row');
  await p.screenshot({path:path.join(dir,`menubar-home-long-${colorScheme}.png`)});
  await p.evaluate(m=>window.cuejackUpdate(m),home);
  // The orbit: the orchestrator's executors circle its logo, one circles a Lobby session's; the switch turns it off.
  const orbit=read('orbit.json');orbit.online=true;
  await p.evaluate(m=>window.cuejackUpdate(m),orbit);
  assert.deepEqual(await p.locator('.orbit').evaluateAll(n=>n.map(o=>o.getAttribute('aria-label'))),['5 executors: 0 need you, 4 working, 1 idle, 0 queued','1 executor: 0 need you, 1 working, 0 idle, 0 queued']);
  assert.equal(await p.locator('.orbit .orb-p.live').count(),5);
  await p.screenshot({path:path.join(dir,`menubar-home-orbit-${colorScheme}.png`)});
  await auroraBehind(p,`${colorScheme}/home-orbit`,['orbit','row','connected']);
  // In one list, a row with an orbit and a row without one have one logo center and one text start; the planets (on
  // their whole circle) and "+N" stay in the page and before the text; the orbit does not make a plain row taller.
  const rows=()=>p.evaluate(()=>[...document.querySelectorAll('.agent-open')].map(o=>{const av=o.querySelector('.av').getBoundingClientRect(),cx=av.x+av.width/2,cy=av.y+av.height/2,r=o.getBoundingClientRect(),
   ink=[...o.querySelectorAll('.orb-p')].map(n=>{const b=n.getBoundingClientRect();return Math.hypot(b.x+b.width/2-cx,b.y+b.height/2-cy)+b.width/2;}),more=o.querySelector('.orb-more')?.getBoundingClientRect();
   return {list:o.closest('.agent').parentElement,name:o.querySelector('.agent-name').textContent,orbit:!!o.querySelector('.orbit'),cx,cy,tx:o.querySelector('.agenttext').getBoundingClientRect().x,top:r.y,bottom:r.bottom,h:r.height,
    reach:Math.max(0,...ink),more:more&&{left:more.x,right:more.right}};}).map(({list,...x})=>({...x,list:[...document.querySelectorAll('*')].indexOf(list)})));
  const lineUp=async(want)=>{const all=await rows(),lists=Object.values(Object.groupBy(all,r=>r.list)).filter(l=>l.some(r=>r.orbit)&&l.some(r=>!r.orbit));
   assert.ok(lists.length>=want,'lists that mix rows with and without an orbit: '+lists.length);
   for(const l of lists)for(const r of l){assert.ok(Math.abs(r.cx-l[0].cx)<0.5&&Math.abs(r.tx-l[0].tx)<0.5,'a row is out of line: '+JSON.stringify(l.map(({name,cx,tx})=>({name,cx,tx}))));}
   for(const r of all.filter(r=>r.orbit)){assert.ok(r.cx-r.reach>=0&&r.cx+r.reach<=r.tx&&r.cy-r.reach>=r.top&&r.cy+r.reach<=r.bottom,'the orbit leaves its room: '+JSON.stringify(r));
    if(r.more)assert.ok(r.more.left>=0&&r.more.right<=r.tx,'"+N" leaves its room: '+JSON.stringify(r));}return all;};
  const withOrbit=await lineUp(2);
  {const m=JSON.parse(JSON.stringify(orbit)),w=m.presentation.repositories[0].workspaces.find(w=>w.agents?.some(a=>a.kind==='executor')),a=w.agents.find(a=>a.kind==='executor');
   for(let i=0;i<5;i++)w.agents.push({...a,handle:a.handle+'-'+i});await p.evaluate(m=>window.cuejackUpdate(m),m);
   assert.ok((await lineUp(2)).some(r=>r.more),'"+N" shows');await p.evaluate(m=>window.cuejackUpdate(m),orbit);}
  await p.evaluate(m=>window.cuejackUpdate(m),{...orbit,settings:{...orbit.settings,orbit:false}});assert.equal(await p.locator('.orbit').count(),0,'the switch hides it');
  {const off=await rows();for(const r of withOrbit.filter(r=>!r.orbit))assert.equal(off.find(o=>o.name===r.name).h,r.h,'a row without an orbit got taller: '+r.name);}
  // The logo's room does not take the text's width: a plain row's text is the row less 40 px (4 px padding, the 24 px
  // logo, 12 px before the text), and a paired Mac's reason filled to within 4 px of that width stays one line in a
  // 40 px row.
  {const m=JSON.parse(JSON.stringify(orbit)),a=m.machines[0].tree.repositories[0].workspaces[0].agents[0],put=t=>{Object.assign(a,{needsYou:true,currentActivity:t});return p.evaluate(m=>window.cuejackUpdate(m),m);};
   const row=()=>p.evaluate(()=>{const o=[...document.querySelectorAll('.agent-open')].find(o=>o.querySelector('.agent-name').textContent==='store-orchestrator'),l=o.querySelector('.reason'),g=document.createRange();g.selectNodeContents(l);
    return {w:o.getBoundingClientRect().width,h:o.getBoundingClientRect().height,tw:o.querySelector('.agenttext').getBoundingClientRect().width,text:l.textContent,font:getComputedStyle(l).font,lines:new Set([...g.getClientRects()].map(r=>Math.round(r.top))).size};});
   const what='Allow access to the project deployment settings and the release keys';await put(what);let r=await row();
   const fill=await p.evaluate(([r,what])=>{const c=document.createElement('canvas').getContext('2d'),pre=r.text.slice(0,-what.length),w=r.w-40;c.font=r.font;let s=what;while(c.measureText(pre+s).width>w)s=s.slice(0,-1);while(c.measureText(pre+s+'.').width<=w)s+='.';return {s,width:c.measureText(pre+s).width,w};},[r,what]);
   assert.ok(fill.width>fill.w-4,'the reason is not at the wrap boundary: '+JSON.stringify(fill));
   await put(fill.s);r=await row();
   assert.ok(Math.abs(r.tw-(r.w-40))<0.5&&r.lines===1&&r.h===40,'a paired plain row lost text width or got taller: '+JSON.stringify(r));
   await p.evaluate(m=>window.cuejackUpdate(m),orbit);}
  // The motion of a new model while the popover shows: a new task is dealt from its caller's logo, a report turns its
  // card, a removed row slides out; at the end no event leaves a transform, a fly card or a hidden slot.
  await p.evaluate(m=>window.cuejackUpdate(m),orbit);await p.evaluate(()=>window.cuejackShown(true));
  {const next=JSON.parse(JSON.stringify(orbit)),cards=next.presentation.repositories.flatMap(r=>r.workspaces).filter(w=>w.card),by=t=>cards.find(w=>w.card.title===t);
   const rb=by('light-switch');rb.card.rows.push({...rb.card.rows[0],taskId:'task_dealt',nickname:'Vega',line:'Starting the session',kind:'waits'});
   const poc=by('c7-odd-tile');poc.card.rows[0].kind='reported';poc.card.rows[0].line='Report ready';poc.card.rows[0].card=withFace(poc.card.rows[0].card,'ok');by('audit-r4-b').card.rows=[];
   await p.emulateMedia({reducedMotion:'no-preference'});
   // The one-shots stand at their start, so a check never comes too late on a busy machine.
   await p.evaluate(m=>{window.cuejackUpdate(m);document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.pause();});},next);
   assert.ok(await p.locator('.fx .cj-fly').count()>=1,'a new task is dealt');assert.equal(await p.locator('.trow[data-task="task_dealt"] .tk.dealing').count(),1,'its slot waits for the card');
   assert.ok(await p.evaluate(()=>document.querySelector('.trow[data-task="task_poc"] .tk').getAnimations().length>0),'the reported card turns');
   assert.equal(await p.locator('.trow[data-task="task_au2"][inert]').count(),1,'the removed row slides out');
   for(let i=0;i<4;i++){await p.evaluate(()=>document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.finish();}));await p.waitForTimeout(30);}
   assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('#main [style*="transform"]:not(.orb-p), .cj-fly, .dealing, .trow[inert]')].map(n=>n.className)),[],'nothing is left of the events');
   assert.equal(await p.locator('.trow[data-task="task_poc"] .tk.done').count(),1);
   // Every animation the page starts, with its node, duration and properties.
   await p.evaluate(()=>{window.anims=[];const real=Element.prototype.animate;Element.prototype.animate=function(k,o){anims.push({task:this.closest('.trow')?.dataset.task||'',cls:String(this.className),own:this.dataset?.task||'',d:o.duration,delay:o.delay||0,gather:this.dataset?.gather||'',keys:[...new Set(k.flatMap(f=>Object.keys(f)))].filter(x=>x!=='offset'&&x!=='easing')});return real.call(this,k,o);};});
   const settle=async()=>{for(let i=0;i<5;i++){await p.evaluate(()=>document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.finish();}));await p.waitForTimeout(30);}};
   // The one-shots stand at their start until settle, so a check never comes too late on a busy machine.
   const show=async m=>{await p.evaluate(m=>{anims.length=0;window.cuejackUpdate(m);document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.pause();});},m);};
   // The first task of a new branch is dealt too, and lands on its slot as the final layout has it.
   const repo=next.presentation.repositories.find(r=>r.workspaces.some(w=>w.identity==='wsp_role')),src=repo.workspaces.find(w=>w.identity==='wsp_role');
   const branch=(id,task)=>{const w=JSON.parse(JSON.stringify(src)),h='claude-impl-'+id;w.identity=w.workspaceId=id;w.label=w.card.title=id;w.path='/w/'+id;w.agents[0].handle=h;w.card.rows=[{...w.card.rows[0],taskId:task,handle:h,nickname:'Lyra'}];return w;};
   const nb=JSON.parse(JSON.stringify(next));nb.presentation.repositories.find(r=>r.path===repo.path).workspaces.push(branch('fresh-branch','task_nb'));
   await show(nb);
   const land=await p.evaluate(()=>{document.getAnimations().filter(a=>!(a instanceof CSSAnimation)).forEach(a=>{a.pause();a.currentTime=a.effect.getComputedTiming().endTime-0.01;});
    const fly=[...document.querySelectorAll('.fx .cj-fly')].find(f=>f.dataset.deal),slot=document.querySelector('.trow[data-task="task_nb"] .tk'),r=n=>n.getBoundingClientRect();
    if(!fly||!slot)return {fly:!!fly,slot:!!slot};const f=r(fly),s=r(slot);return {dx:Math.abs(f.left+f.width/2-s.left-s.width/2),dy:Math.abs(f.top+f.height/2-s.top-s.height/2),dw:Math.abs(f.width-s.width),dh:Math.abs(f.height-s.height)};});
   assert.ok(land.dx<1&&land.dy<1&&land.dw<1&&land.dh<1,'the new branch\'s first task lands on its slot: '+JSON.stringify(land));
   await p.evaluate(()=>document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.play();}));await settle();
   // A view change in the middle of a deal ends it: no fly card and no waiting slot stay.
   const nb2=JSON.parse(JSON.stringify(nb));nb2.presentation.repositories.find(r=>r.path===repo.path).workspaces.push(branch('second-branch','task_nb2'));
   await show(nb2);assert.ok(await p.locator('.fx .cj-fly').count()>0,'a deal is in flight');
   await p.locator('nav [data-tab="usage"]').click();
   assert.deepEqual(await p.evaluate(()=>[document.querySelector('.fx')?.children.length||0,document.querySelectorAll('.dealing').length]),[0,0],'the view change clears the effects');
   await p.locator('nav [data-tab="ws"]').click();
   // A batch of removals: at most six rows slide out, in their order; the rest leave at once.
   const rowsOf=(m,n)=>{const c=JSON.parse(JSON.stringify(m)),w=c.presentation.repositories.find(r=>r.path===repo.path).workspaces.find(w=>w.identity==='fresh-branch');w.card.rows=Array.from({length:n},(_,i)=>({...w.card.rows[0],taskId:'task_many'+i}));return c;};
   await show(rowsOf(nb2,10));await settle();
   await show(rowsOf(nb2,0));
   assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('.trow[inert]')].map(n=>n.dataset.task)),[0,1,2,3,4,5].map(i=>'task_many'+i),'six rows slide out, in order; the rest leave at once');
   await settle();
   // After Usage, Home's orbits move again; they stop under Reduce Motion and move when it is off again.
   const planet=()=>p.evaluate(()=>[...document.querySelectorAll('.orbit .orb-p[data-h]')].map(n=>n.style.transform).join());
   const moves=async()=>{const a=await planet();await p.waitForTimeout(150);return a!==await planet();};
   const soon=async f=>{for(let i=0;i<10;i++)if(await f())return true;return false;};
   assert.ok(await moves(),'the orbit moves after Usage and back');
   await p.emulateMedia({reducedMotion:'reduce'});assert.ok(await soon(async()=>!await moves()),'Reduce Motion stops it');
   await p.emulateMedia({reducedMotion:'no-preference'});assert.ok(await soon(moves),'and it moves again when Reduce Motion is off');
   // A NOGO report turns its card face up, then half a circle: it stands on its head; no transform stays.
   const nogo=JSON.parse(JSON.stringify(nb2)),m5=nogo.presentation.repositories.flatMap(r=>r.workspaces).flatMap(w=>w.card?.rows||[]).find(r=>r.taskId==='task_m5');
   assert.ok(m5,'the fixture has task_m5');Object.assign(m5,{kind:'reported',verdict:'NOGO',line:'Report ready',card:withFace(m5.card,'nogo')});
   await show(nogo);await settle();
   assert.deepEqual(await p.evaluate(()=>anims.filter(a=>a.task==='task_m5'&&/\btk\b/.test(a.cls)).map(a=>a.d)),[110,230],'up, then half a circle');
   assert.equal(await p.evaluate(()=>{const c=document.querySelector('.trow[data-task="task_m5"] .tk');return getComputedStyle(c).transform+' '+c.querySelector('.card-art').dataset.face;}),'none nogo');
   assert.equal(await p.locator('.trow[data-task="task_m5"] .tk.done').count(),1);
   // Under Reduce Motion every one-shot is a 120 ms fade; a moved row fades instead of gliding.
   await p.emulateMedia({reducedMotion:'reduce'});
   const less=JSON.parse(JSON.stringify(nogo));less.presentation.repositories.find(r=>r.path===repo.path).workspaces.splice(1,1);
   const lessPoc=less.presentation.repositories.flatMap(r=>r.workspaces).find(w=>w.identity==='wsp_poc');lessPoc.card.rows[0].card=withFace(lessPoc.card.rows[0].card,'nogo');
   await show(less);await settle();
   const reducedAnims=await p.evaluate(()=>anims);
   assert.ok(reducedAnims.length>0&&reducedAnims.every(a=>a.d===120&&(a.cls==='cj-fly'||!a.keys.includes('transform'))),'only 120 ms fades: '+JSON.stringify(reducedAnims));
   assert.ok(reducedAnims.some(a=>/^bcard/.test(a.cls)),'a moved card fades: '+JSON.stringify(reducedAnims));
   await p.emulateMedia({reducedMotion:'no-preference'});
   // Two requests, each with Always allow listed first: one brand button, Allow once of the first; after the first
   // leaves, its outgoing copy has none, so there is still one.
   const ask=(id,task)=>({kind:'approval',id,taskId:task,summary:'Bash',options:[{optionId:'always',name:'Always allow',kind:'allow_always'},{optionId:'yes',name:'Yes',kind:'allow_once'},{optionId:'no',name:'No',kind:'reject_once'}]});
   await show({...less,needs:[ask('apr_1','task_rb'),ask('apr_2','task_poc')]});await settle();
   assert.deepEqual(await p.locator('#main button.primary').allTextContents(),['Allow once']);
   await show({...less,needs:[ask('apr_2','task_poc')]});
   assert.ok(await p.locator('#main [inert]').count()>0,'the first card leaves');
   assert.deepEqual(await p.locator('#main button.primary').allTextContents(),['Allow once'],'one brand button while it leaves');
   await settle();
   // A canceled task's row (its chain link says canceled) burns its card where it was, in one of three
   // variants picked once at random, then slides out; a row that leaves without that evidence only slides out.
   const cardsOf=m=>m.presentation.repositories.flatMap(r=>r.workspaces).filter(w=>w.card),clone=x=>JSON.parse(JSON.stringify(x));
   const ta=cardsOf(less).flatMap(w=>w.card.rows).find(r=>r.kind==='working').taskId;
   // The presentation lists the canceled tasks of a complete read (Presentation.Canceled); a fixture that cancels a
   // task lists it as the Go code would.
   const listCanceled=(p,...ids)=>{p.canceled=[...(p.canceled||[]),...ids];};
   const drop=(m,canceled)=>{const c=clone(m),w=cardsOf(c).find(w=>w.card.rows.some(r=>r.taskId===ta));w.card.rows=w.card.rows.filter(r=>r.taskId!==ta);let l=w.card.chain.find(l=>l.taskId===ta);if(!l)w.card.chain.push(l={taskId:ta,title:'x'});l.dot='off';l.card=withFace(l.card,'ended');if(canceled){l.canceled=true;listCanceled(c.presentation,ta);}else delete l.canceled;return c;};
   const leftovers=()=>p.evaluate(()=>[...document.querySelectorAll('canvas.burn, .fx .spark, .trow[inert], #main .burning')].map(n=>n.tagName+'.'+n.className));
   for(const [r,k] of [[.1,'A'],[.5,'B'],[.9,'C']]){
    await show(less);await settle();await p.evaluate(r=>{window.realRandom=window.realRandom||Math.random;Math.random=()=>r;},r);
    await show(drop(less,true));
    assert.equal(await p.locator('canvas.burn').count(),1,k+': the canceled row\'s card burns');
    assert.equal(await p.locator('canvas.burn').getAttribute('data-variant'),k,'Math.random '+r+' picks '+k);
    assert.equal(await p.locator(`.trow[inert][data-task="${ta}"]`).count(),1,k+': its row stays while it burns');
    assert.equal(await p.locator(`.trow[inert][data-task="${ta}"] .tk.burning`).count(),1,k+': the canvas draws the card while it burns');
    await settle();await settle();assert.deepEqual(await leftovers(),[],k+': nothing is left of the burn');}
   await p.evaluate(()=>{Math.random=window.realRandom;});
   await show(less);await settle();await show(drop(less,false));
   assert.equal(await p.locator('canvas.burn').count(),0,'no evidence, no burn');assert.equal(await p.locator(`.trow[inert][data-task="${ta}"]`).count(),1,'the row slides out');await settle();
   // A burn is a claim of one source's complete, current read: no burn on a stale, failed or cut read (the cut as the
   // service gives it: its counts and no complete), nor on a read without complete alone, nor when the presentation
   // does not list the task as canceled (its one decision), nor from another machine's link for the same task id; the
   // row only slides out.
   const peerLink=m=>{const c=clone(m);c.machines=c.machines.map(x=>({...x}));const t=c.machines.find(x=>x.tree);const w=t.tree.repositories.flatMap(r=>r.workspaces).find(w=>w.card);w.card.chain=[...(w.card.chain||[]),{taskId:ta,dot:'off',title:'x',canceled:true,card:withFace({},'ended')}];listCanceled(t.tree,ta);return c;};
   for(const [name,make] of [['stale',m=>({...m,stale:true})],['failed',m=>({...m,readFault:'failed'})],['notShown',m=>({...m,status:{...m.status,notShown:{swarms:1},complete:false}})],['tasksLeftOut',m=>({...m,status:{...m.status,tasksLeftOut:1,complete:false}})],['not complete',m=>({...m,status:{...m.status,complete:false}})],['not listed',m=>({...m,presentation:{...m.presentation,canceled:[]}})]]){
    await show(less);await settle();await show(make(drop(less,true)));
    assert.equal(await p.locator('canvas.burn').count(),0,name+': no burn');await settle();await settle();
    assert.deepEqual(await leftovers(),[],name+': nothing is left');}
   await show(less);await settle();await show(peerLink(drop(less,false)));
   assert.equal(await p.locator('canvas.burn').count(),0,'another machine\'s link is no evidence for this row');await settle();
   // Adjacent removals between surviving rows keep their order, and each canvas stays on its own card while earlier
   // rows burn out and slide away.
   const six=clone(less),w6=cardsOf(six).find(w=>w.card.rows.some(r=>r.taskId===ta));w6.card.rows=Array.from({length:6},(_,i)=>({...w6.card.rows[0],taskId:'mm_'+i,kind:'working',need:undefined}));
   w6.card.chain=[...(w6.card.chain||[]),...w6.card.rows.map(r=>({taskId:r.taskId,title:'x',card:withFace({},'working')}))];
   await show(six);await settle();
   const four=clone(six),w4=cardsOf(four).find(w=>w.card.rows.some(r=>r.taskId==='mm_0'));w4.card.rows=w4.card.rows.filter(r=>r.taskId==='mm_0'||r.taskId==='mm_5');for(const l of w4.card.chain)if(/^mm_[1-4]$/.test(l.taskId)){l.dot='off';l.card=withFace(l.card,'ended');l.canceled=true;listCanceled(four.presentation,l.taskId);}
   await show(four);
   assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('.trow[data-task^="mm_"]')].map(n=>n.dataset.task)),['mm_0','mm_1','mm_2','mm_3','mm_4','mm_5'],'the outgoing rows keep their order');
   // Read in the page on every frame until the last burn ends, so a busy machine cannot look too late.
   const burning=await p.evaluate(()=>new Promise(done=>{document.getAnimations().forEach(a=>a.play());let worst=0,cards=new Set(),alone=0;const look=()=>{const now=[...document.querySelectorAll('.tk.burning')];if(!now.length)return done({worst,cards:cards.size,alone});if(now.length<4)alone++;
    for(const c of now){cards.add(c);const r=c.getBoundingClientRect(),q=c.querySelector('canvas.burn').getBoundingClientRect();worst=Math.max(worst,Math.abs(q.left+q.width/2-r.left-r.width/2),Math.abs(q.top+q.height/2-r.top-r.height/2));}requestAnimationFrame(look);};look();}));
   assert.ok(burning.cards===4&&burning.worst<1.5&&burning.alone>0,'each burning card has its canvas on it, also while earlier rows leave: '+JSON.stringify(burning));
   await settle();await settle();await settle();assert.deepEqual(await leftovers(),[],'the four burns leave nothing');
   // An answered need: the lifted card lowers to its place (220 ms).
   const needy=clone(less),nr=cardsOf(needy).flatMap(w=>w.card.rows).find(r=>r.taskId===ta);Object.assign(nr,{need:needFor('approval','apr_x'),kind:'needs-you',card:withFace(nr.card,'approval')});
   // A settle is a claim of a current read: a stale view whose need is gone settles nothing.
   await show(less);await settle();await show(needy);await settle();await show({...less,stale:true});
   assert.deepEqual(await p.evaluate(t=>anims.filter(a=>a.task===t&&a.d===220).length,ta),0,'a stale view settles nothing');
   await show(needy);await settle();assert.equal(await p.locator(`.trow[data-task="${ta}"] .tk.needs`).count(),1);await show(less);
   assert.deepEqual(await p.evaluate(t=>anims.filter(a=>a.task===t&&/\btk\b/.test(a.cls)).map(a=>[a.d,a.keys.join()]),ta),[[220,'transform']],'the card settles');await settle();
   // A session that closed: its circle goes out as its row slides out; a planet that left its orbit sinks into the logo.
   const agentsOf=m=>m.presentation.repositories.flatMap(r=>r.workspaces).flatMap(w=>w.agents||[]);
   const exec=agentsOf(less).find(a=>a.kind==='executor'&&a.originator&&a.status==='working');
   const closed=clone(less);for(const w of closed.presentation.repositories.flatMap(r=>r.workspaces))w.agents=(w.agents||[]).filter(a=>a.handle!==exec.handle);
   await show(closed);
   assert.ok(await p.evaluate(()=>anims.some(a=>/\borb-p\b/.test(a.cls)&&a.d===220)),'the planet sinks: '+JSON.stringify(await p.evaluate(()=>anims)));
   await settle();await show(less);await settle();
   // A planet pushed past the eight shown, or whose state changed, is no closed context: nothing sinks.
   const crowd=clone(less),wsx=crowd.presentation.repositories.flatMap(r=>r.workspaces).find(w=>(w.agents||[]).some(a=>a.handle===exec.handle)),base=wsx.agents.find(a=>a.handle===exec.handle);
   for(let i=0;i<5;i++)wsx.agents.push({...base,handle:base.handle+'-x'+i,status:'idle'});
   await show(crowd);await settle();const busy=clone(crowd);for(const a of busy.presentation.repositories.flatMap(r=>r.workspaces).flatMap(w=>w.agents||[]))if(/-x\d$/.test(a.handle))a.status='working';else if(a.kind==='executor'&&a.originator)a.status='idle';
   await show(busy);assert.equal(await p.evaluate(()=>anims.filter(a=>/\borb-p\b/.test(a.cls)).length),0,'no sink when every executor stays live');await settle();
   const handles=agentsOf(less).map(a=>a.handle),rowAgent=(await p.evaluate(()=>[...document.querySelectorAll('#main [data-k^="a:"]')].map(n=>n.dataset.k.slice(2)))).filter(k=>handles.includes(k)).pop();
   assert.ok(rowAgent,'an agent row shows');
   const gone=clone(less);for(const w of gone.presentation.repositories.flatMap(r=>r.workspaces))w.agents=(w.agents||[]).filter(a=>a.handle!==rowAgent);
   await show(gone);assert.ok(await p.evaluate(()=>anims.some(a=>/^aurora/.test(a.cls)&&a.d===160)),'the circle goes out: '+rowAgent);await settle();
   // A paired Mac's views through the real paths (TestHomePeerCutIsNotComplete: the view route's fit, then shapeMachines):
   // a whole view that cancels task_m6 burns its card and sinks its executor's planet; the same view fitted keeps the
   // canceled link but is not complete, so nothing burns; a fit that only leaves a live executor out sinks nothing.
   {const peer=n=>({...read('peer-'+n+'.json'),online:true}),sinks=()=>p.evaluate(()=>anims.filter(a=>/\borb-p\b/.test(a.cls)&&a.d===220).length);
    await show(peer('before'));await settle();await show(peer('canceled'));
    assert.equal(await p.locator('canvas.burn').count(),1,'a paired Mac\'s complete view burns its canceled card');assert.ok(await sinks()>0,'and sinks the planet');
    await settle();await settle();await show(peer('before'));await settle();await show(peer('canceled-fit'));
    assert.equal(await p.locator('canvas.burn').count(),0,'a fitted view that keeps the canceled link burns nothing');assert.equal(await sinks(),0,'nor sinks');
    await settle();await settle();await show(peer('before'));await settle();await show(peer('omit-fit'));
    assert.equal(await sinks(),0,'a fit that leaves a live executor out sinks nothing');
    assert.equal(await p.evaluate(()=>anims.filter(a=>/^aurora/.test(a.cls)&&a.d===160).length),0,'nor snuffs');
    await settle();await show(less);await settle();}
   // A paired Mac's view that goes stale, and comes back: its old look fades out over the new one (200 ms).
   const staleM=clone(less);staleM.machines.forEach(m=>{m.stale=true;});
   for(const m of [staleM,less]){await show(m);assert.ok(await p.evaluate(()=>anims.some(a=>a.d===200&&a.keys.join()==='opacity')),'a 200 ms crossfade');await settle();
    assert.equal(await p.evaluate(()=>document.querySelectorAll('#main [inert]').length),0,'nothing is left of it');}
   // Under Reduce Motion the dim and its recovery are a 120 ms opacity change.
   await p.emulateMedia({reducedMotion:'reduce'});
   for(const m of [staleM,less]){await show(m);assert.ok(await p.evaluate(()=>anims.some(a=>a.d===120&&a.keys.join()==='opacity')),'a 120 ms crossfade under Reduce Motion');await settle();}
   assert.equal(await p.evaluate(()=>getComputedStyle(document.getElementById('main')).transitionDuration),'0.12s','this Mac\'s stopped dim: 120 ms');
   // Under Reduce Motion the burn is a 120 ms fade: no canvas.
   await show(less);await settle();await show(drop(less,true));
   assert.equal(await p.locator('canvas.burn').count(),0,'no burn under Reduce Motion');
   assert.ok(await p.evaluate(t=>anims.some(a=>a.task===t&&/\btk\b/.test(a.cls)&&/\bcanceled\b/.test(a.cls)&&a.d===120&&a.keys.join()==='opacity'),ta),'the canceled card fades in 120 ms: '+JSON.stringify(await p.evaluate(()=>anims)));
   assert.ok(await p.evaluate(()=>anims.every(a=>a.d===120)),'only fades: '+JSON.stringify(await p.evaluate(()=>anims)));
   await settle();await p.emulateMedia({reducedMotion:'no-preference'});await show(less);await settle();}
  await p.evaluate(()=>window.cuejackShown(false));await p.emulateMedia({reducedMotion:null});
  // The swarm: one row per swarm with its hand, the roster on open, the parent and member pages; each inside 380 px,
  // each text at AA; then its motion while the popover shows: a new swarm deals one card per member from its
  // caller's logo (at most six), the finalizer's card turns face up on the report, an accepted swarm is gathered to
  // the strip's done pile and its row leaves.
  {const sw=read('swarm.json');sw.online=true;
   // The controller ends the page's actions and its view answers the last ask of the tokens.
   {const ask=await p.evaluate(()=>{window.cuejackBusy(false);return calls.filter(x=>x.action==='tokens').at(-1);});if(ask){const {action,seq,...asked}=ask;sw.tokens={...sw.tokens,seq,asked};}}
   await p.evaluate(m=>window.cuejackUpdate(m),sw);
   const lay=await p.evaluate(()=>[...document.querySelectorAll('.swarm .swtop')].map(t=>{const r=x=>x.getBoundingClientRect(),h=t.querySelector('.hand'),ti=t.querySelector('.swtitle');return {t:ti.textContent.slice(0,12),overlap:r(ti).right>r(h).left+.5,hand:r(h).right,doc:document.documentElement.scrollWidth};}));
   assert.ok(lay.length===7&&lay.every(x=>!x.overlap&&x.hand<=380&&x.doc<=380),'swarm rows inside 380 px: '+JSON.stringify(lay));
   assert.deepEqual(await lowContrast(p,'.swarm, #now'),[],'the swarm rows and the strip');
   assert.match(await p.locator('#now').innerText(),/^\d+ working\s+11 done today\s+1\.6M tokens$/);
   assert.equal(await p.locator('.swarm[data-swarm="task_big-port"] .hand .hc').count(),6);
   await p.screenshot({path:path.join(dir,`menubar-swarm-${colorScheme}.png`)});
   await auroraBehind(p,`${colorScheme}/swarm`,['orbit']);
   // A folded project keeps its height and shows its four most urgent cards, then +N; open it has none.
   {const proj=()=>p.evaluate(()=>{const n=document.querySelector('.proj'),h=n.querySelector('.hand');return {height:n.offsetHeight,faces:[...n.querySelectorAll('.hc>.card-art')].map(c=>c.dataset.face),more:h?.querySelector('.more')?.textContent,label:h?.getAttribute('aria-label')};});
    const open=await proj();await p.locator('.proj').first().click();const folded=await proj();
    assert.deepEqual([open.faces,folded.height],[[],open.height]);assert.deepEqual(folded.faces,['approval','fail','back','ok']);assert.match(folded.more,/^\+\d+$/);assert.match(folded.label,/^\d+ tasks, 1 need you$/);
    await p.screenshot({path:path.join(dir,`menubar-project-folded-${colorScheme}.png`)});await p.locator('.proj').first().click();}
   // A folded project's hand is on the clock too, with no new read: its card at work turns silent at its deadline, and
   // the branch says so then, not ten minutes after its clock's time.
   {const own=await browser.newContext({viewport:{width:380,height:980},colorScheme}),q=await own.newPage(),t=Date.parse(read('clock.json').now),m=read('swarm.json'),at=ms=>new Date(t+ms).toISOString();m.online=true;m.needs=[];
    m.presentation.repositories=m.presentation.repositories.slice(0,1);const r=m.presentation.repositories[0];r.workspaces=r.workspaces.filter(w=>w.swarms?.[0]?.taskId==='task_readme-pass'||w.card?.rows?.some(x=>x.kind==='working')).slice(0,1);
    const w=r.workspaces[0],one=read('home.json').presentation.repositories.flatMap(x=>x.workspaces).flatMap(x=>x.card?.rows||[]).find(x=>x.kind==='working'&&x.card.silent);
    w.swarms=[];w.swarmRows=[];w.agents=[];w.card.needs=0;w.card.rows=[{...one,clockAt:at(-60000),card:{...one.card,silent:{...one.card.silent,at:at(150000)}}}];
    await q.clock.install({time:new Date(t)});await q.addInitScript(()=>{window.webkit={messageHandlers:{cuejack:{postMessage(){}}}};});await q.goto(pageURL);
    await q.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);},m);const face=()=>q.evaluate(()=>[document.querySelectorAll('.bcard').length,document.querySelector('.proj .card-art').dataset.face]);
    await q.locator('.proj').click();assert.deepEqual(await face(),[0,'working']);await q.clock.runFor(125000);assert.deepEqual(await face(),[0,'working']);await q.clock.runFor(60000);assert.deepEqual(await face(),[0,'silent']);
    await q.locator('.proj').click();assert.match(await q.locator('.live.silent').innerText(),/^silent [45]m$/);await own.close();}
   // A published NOGO beside its card: the row with its roster, and the parent's page.
   {const nogo=read('swarm-nogo.json');nogo.online=true;for(const r of nogo.presentation.repositories)r.workspaces=r.workspaces.filter(w=>w.swarms?.[0]?.taskId==='task_pay-form');nogo.needs=[];
    await p.evaluate(m=>window.cuejackUpdate(m),nogo);await p.locator('.swarm .swchev').click();assert.deepEqual(await lowContrast(p,'.swarm'),[],'a NOGO swarm');
    assert.match(await p.locator('.swarm-reason').innerText(),/^lead · NOGO/);assert.ok(await p.evaluate(()=>[...document.querySelectorAll('.mem .st')].every(n=>n.scrollWidth<=n.clientWidth+1&&n.offsetHeight<=20)),'the roster\'s words fit');
    await p.screenshot({path:path.join(dir,`menubar-swarm-nogo-${colorScheme}.png`)});await p.locator('.swarm .swchev').click();
    await p.evaluate(m=>window.cuejackUpdate(m),{...nogo,detail:read('swarm-parent-nogo.json')});assert.deepEqual(await lowContrast(p,'#main'),[],'its page');
    await p.screenshot({path:path.join(dir,`menubar-swarm-parent-nogo-${colorScheme}.png`)});await p.evaluate(m=>window.cuejackUpdate(m),sw);}
   // Long names, Latin and wide: the names shrink and are cut; a count, a hand, an age, a mark and a button stay whole
   // and inside the row, and a folded project keeps its height.
   for(const [what,name] of [['latin','abcdefghijklmnop'],['longer','abcdefghijklmnopqrstuvwxyz-0123456789'],['wide','重构结账页面的购物车'],['wider','重构结账页面的购物车与支付流程并补齐端到端测试'],['rocket','重构：结账页 🚀']]){
    const m=JSON.parse(JSON.stringify(sw)),repo=m.presentation.repositories[0],w=repo.workspaces.find(w=>w.swarms?.length);repo.name=name;m.here=name+' Mac';
    for(const s of w.swarms){s.title=name+name;for(const x of s.members)x.name=name;}
    const add=clone0(read('home.json').presentation.repositories[0].workspaces.find(x=>x.card?.rows.length));add.card.title=name;for(const r of add.card.rows)Object.assign(r,{line:name+name+name,verdict:'NOGO',need:needFor('question','q_1'),card:withFace(r.card,'question')});repo.workspaces.push(add);
    await p.evaluate(m=>window.cuejackUpdate(m),m);await p.locator('.swarm .swchev').first().click();
    const out=()=>p.evaluate(()=>[...document.querySelectorAll('.proj,.swtop,.trow,.mem,.btop')].flatMap(row=>{const R=row.getBoundingClientRect();return [...row.querySelectorAll('.hand,.more,.proj-count,.age,.swchev,.pill,.badge,.chain,.tnick')].filter(n=>{const r=n.getBoundingClientRect();return r.right>R.right+.5||r.left<R.left-.5||n.scrollWidth>n.clientWidth+1&&getComputedStyle(n).overflow!=='visible';}).map(n=>row.className+' > '+n.className);}));
    assert.deepEqual(await out(),[],what+': the rows keep their fixed parts');assert.ok(await p.evaluate(()=>document.getElementById('main').scrollWidth<=380),what+' inside 380 px');
    // A name is in the headings' letters, Latin and Chinese, or wholly in the system's font, as large; no row is higher.
    // The page asks for the Chinese font at the first Chinese name, once.
    const asked=()=>p.evaluate(()=>calls.filter(c=>c.action==='song').length);
    if(what==='wide'){assert.equal(await p.locator('.proj-name').first().evaluate(n=>n.matches('.letters')),false,'the system\'s font until the Chinese one is here');assert.equal(await asked(),1);await p.evaluate(song());await p.waitForFunction(()=>document.fonts.size===2);assert.deepEqual(await p.evaluate(()=>[...document.fonts].map(f=>f.weight)),['100 900','900'],'no weight is made up');}
    assert.equal(await asked(),/^l/.test(what)?0:1,what);
    assert.deepEqual(await p.locator('.proj-name').first().evaluate(n=>{const s=getComputedStyle(n);return [s.fontFamily.includes('Grenze Gotisch'),s.fontSize,s.fontWeight];}),[what!=='rocket','18px','600'],what);
    const height=await p.locator('.proj').first().evaluate(n=>n.offsetHeight);assert.equal(height,24,what);assert.deepEqual(await p.evaluate(()=>[...document.fonts].map(f=>f.status)),/^l/.test(what)?['loaded']:['loaded','loaded'],'the page loads its fonts');
await p.locator('.proj').first().click();
    const line=await p.locator('.proj').first().evaluate(n=>({h:n.offsetHeight,more:n.querySelector('.more')?.textContent,count:n.querySelector('.proj-count').textContent,names:[...n.querySelectorAll('.proj-name,.mch')].map(x=>Math.round(x.getBoundingClientRect().width))}));
    assert.deepEqual(await out(),[],what+': the folded project keeps its fixed parts');assert.ok(line.h===height&&/^\+\d+$/.test(line.more)&&/^\d+ branches$/.test(line.count)&&line.names.every(w=>w>=40),what+': '+JSON.stringify(line));
    if(what==='longer'||what==='wide')await p.screenshot({path:path.join(dir,`menubar-long-names-${what}-${colorScheme}.png`)});
    await p.locator('.proj').first().click();await p.locator('.swarm .swchev').first().click();}
   // The Chinese font comes for full-width marks alone too. Its answer between Tab and Enter changes the names in place:
   // the focus stays and a composition holds no render.
   {const own=await browser.newContext({viewport:{width:380,height:980},colorScheme}),q=await own.newPage(),m=clone0(sw);m.presentation.repositories=m.presentation.repositories.slice(0,1);m.presentation.repositories[0].name='checkout（beta）';
    await q.clock.setFixedTime(new Date(read('clock.json').now));await q.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s).action);}}}};});await q.goto(pageURL);
    await q.evaluate(m=>window.cuejackUpdate(m),m);const name=q.locator('.proj-name').first(),letters=()=>name.evaluate(n=>n.matches('.letters'));
    assert.deepEqual([await letters(),await q.evaluate(()=>calls.filter(c=>c==='song').length)],[false,1]);
    for(let i=0;i<40&&!await q.evaluate(()=>document.activeElement.matches('.proj'));i++)await q.keyboard.press('Tab');
    await q.evaluate(()=>{window.before=document.activeElement;composing=true;});await q.evaluate(song());
    assert.deepEqual([await letters(),await q.evaluate(()=>[before===document.activeElement,before.matches('.proj'),renderHeld])],[true,[true,true,false]],'the names change in place');
    await q.evaluate(()=>{composing=false;});await q.keyboard.press('Enter');assert.equal(await q.locator('.proj').first().getAttribute('aria-expanded'),'false','Enter folds the project');assert.equal(await letters(),true);await own.close();}
   // Each kind of name as a heading, one under the other.
   {const m=clone0(sw),repo=m.presentation.repositories[0];m.needs=[];m.here='Mac mini';m.presentation.repositories=['garden','重构结账页','checkout 重构','訂單處理','结账页 🚀','把重构结账页面的购物车与支付流程并补齐端到端测试','はなの庭'].map((name,i)=>({...repo,name,path:repo.path+i,workspaces:repo.workspaces.filter(w=>w.agents?.length||w.card).slice(0,1).map(w=>({...w,swarms:[],swarmRows:[]}))}));
    await p.evaluate(m=>window.cuejackUpdate(m),m);assert.deepEqual(await p.locator('.proj-name').evaluateAll(ns=>ns.map(n=>[n.classList.contains('letters'),n.closest('.proj').offsetHeight])),[true,true,true,true,false,true,false].map(x=>[x,24]));
    for(let i=0;i<7;i++)await p.locator('.proj').nth(i).click();
    await p.screenshot({path:path.join(dir,`menubar-heading-names-${colorScheme}.png`)});for(let i=0;i<7;i++)await p.locator('.proj').nth(i).click();}
   await p.evaluate(m=>window.cuejackUpdate(m),sw);
   await p.locator('.swarm[data-swarm="task_checkout-page"] .swchev').click();
   assert.deepEqual(await lowContrast(p,'.roster'),[],'the roster');assert.equal(await p.locator('#main button.pill.needs').count(),1,'one gold Review');
   await p.screenshot({path:path.join(dir,`menubar-swarm-roster-${colorScheme}.png`)});
   await p.locator('.swarm[data-swarm="task_checkout-page"] .swchev').click();
   for(const [f,shot,unread] of [['swarm-parent-open.json','swarm-parent'],['swarm-parent.json','swarm-parent-report'],['swarm-member.json','swarm-member'],['swarm-reported.json','task-need'],['swarm-parent-open.json','swarm-parent-unread',true]]){
    await p.evaluate(m=>window.cuejackUpdate(m),{...sw,detail:{...read(f),...(unread?{unread}:{})}});assert.deepEqual(await lowContrast(p,'#main'),[],shot);
    assert.ok(await p.evaluate(()=>document.documentElement.scrollWidth<=380),shot+' inside 380 px');
    await p.screenshot({path:path.join(dir,`menubar-${shot}-${colorScheme}.png`)});}
   // More members than the list shows at once: it scrolls, and no row is drawn over the next.
   {const d=read('swarm-parent-open.json');d.swarm.members=[...d.swarm.members,...[1,2].flatMap(n=>d.swarm.members.map(m=>({...m,name:m.name+'-'+n,taskId:m.taskId+n})))];await p.evaluate(m=>window.cuejackUpdate(m),{...sw,detail:d});
    const over=await p.evaluate(()=>{const rows=[...document.querySelectorAll('.mem')].map(r=>[r.getBoundingClientRect().top,Math.max(...[...r.children].map(c=>c.getBoundingClientRect().bottom))]);return rows.slice(1).filter((r,i)=>r[0]<rows[i][1]).length;});assert.equal(over,0,'member rows over each other');}
   await p.evaluate(m=>window.cuejackUpdate(m),sw);
   await p.evaluate(()=>window.cuejackShown(true));await p.emulateMedia({reducedMotion:'no-preference'});
   const settle=async()=>{for(let i=0;i<6;i++){await p.evaluate(()=>document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.finish();}));await p.waitForTimeout(30);}};
   const show=async m=>{await p.evaluate(m=>{anims.length=0;window.cuejackUpdate(m);document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.pause();});},m);};
   const clone=x=>JSON.parse(JSON.stringify(x)),swarmOf=(m,id)=>m.presentation.repositories[0].workspaces.find(w=>w.swarms?.[0]?.taskId===id);
   const without=id=>{const m=clone(sw),ws=m.presentation.repositories[0].workspaces;ws.splice(ws.indexOf(swarmOf(m,id)),1);return m;};
   // The deal: four members, four cards, each landing on its slot.
   await show(without('task_checkout-page'));await settle();await show(sw);
   assert.equal(await p.locator('.swarm[data-swarm="task_checkout-page"] .hc.dealing').count(),4,'each slot waits for its card');
   const land=await p.evaluate(()=>{document.getAnimations().filter(a=>!(a instanceof CSSAnimation)).forEach(a=>{a.pause();a.currentTime=a.effect.getComputedTiming().endTime-0.01;});
    const flies=[...document.querySelectorAll('.fx .cj-fly')].filter(f=>f.dataset.deal),slots=[...document.querySelectorAll('.swarm[data-swarm="task_checkout-page"] .hc')],r=n=>n.getBoundingClientRect();
    return {flies:flies.length,off:flies.map((f,i)=>{const a=r(f),b=r(slots[i]);return Math.max(Math.abs(a.left+a.width/2-b.left-b.width/2),Math.abs(a.top+a.height/2-b.top-b.height/2));})};});
   assert.ok(land.flies===4&&land.off.every(d=>d<1.5),'four cards land on their slots: '+JSON.stringify(land));
   await p.evaluate(()=>document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.play();}));await settle();
   // The deal plays one of three variants, picked once per hand: every card of the hand plays it,
   // and each variant lands every card on its slot.
   for(const [r,k] of [[.1,'pop'],[.5,'cut'],[.9,'riffle']]){
    await show(without('task_checkout-page'));await settle();await p.evaluate(r=>{window.realRandom=window.realRandom||Math.random;Math.random=()=>r;},r);await show(sw);
    const got=await p.evaluate(()=>{document.getAnimations().filter(a=>!(a instanceof CSSAnimation)).forEach(a=>{a.pause();a.currentTime=a.effect.getComputedTiming().endTime-0.01;});
     const flies=[...document.querySelectorAll('.fx .cj-fly')].filter(f=>f.dataset.deal),slots=[...document.querySelectorAll('.swarm[data-swarm="task_checkout-page"] .hc')],r=n=>n.getBoundingClientRect();
     return {kinds:[...new Set(flies.map(f=>f.dataset.deal))],off:flies.map((f,i)=>{const a=r(f),b=r(slots[i]);return Math.max(Math.abs(a.left+a.width/2-b.left-b.width/2),Math.abs(a.top+a.height/2-b.top-b.height/2));})};});
    assert.deepEqual(got.kinds,[k],'one variant for the hand: '+JSON.stringify(got));assert.ok(got.off.length===4&&got.off.every(d=>d<1.5),k+' lands every card: '+JSON.stringify(got));
    await p.evaluate(()=>{Math.random=window.realRandom;document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation))a.play();});});await settle();
    assert.equal(await p.evaluate(()=>document.querySelectorAll('.fx .cj-fly, .dealing').length),0,k+': nothing is left');}
   // At most six cards travel.
   await show(without('task_big-port'));await settle();await show(sw);
   assert.equal(await p.evaluate(()=>[...document.querySelectorAll('.fx .cj-fly')].filter(f=>f.dataset.deal).length),6,'six cards travel');await settle();
   // The report: the finalizer's card turns face up.
   const running=clone(sw),pay=swarmOf(running,'task_pay-form').swarms[0];Object.assign(pay,{state:'working',report:false});Object.assign(pay.members[0],{state:'working',status:'working',card:withFace(pay.members[0].card,'working')});pay.working=1;
   await show(running);await settle();await show(sw);await settle();
   assert.deepEqual(await p.evaluate(()=>anims.filter(a=>/^hc /.test(a.cls)&&a.own==='task_pay-form_0').map(a=>a.d)),[120,140],'the finalizer turns face up');
   // Members that turn canceled burn their hand cards, 90 ms apart, then show the ash outline.
   const canc=clone(sw),cp=swarmOf(canc,'task_checkout-page').swarms[0],gone21=cp.members.filter(m=>!m.finalizer&&m.taskId);
   for(const m of gone21){m.state='canceled';m.status='idle';delete m.wait;m.card=withFace(m.card,'canceled');canc.presentation.canceled=[...(canc.presentation.canceled||[]),m.taskId];}
   await show(sw);await settle();await show(canc);
   assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('canvas.burn')].map(c=>c.getAnimations()[0].effect.getTiming().delay)),gone21.map((m,i)=>90*i),'each canceled card burns, 90 ms apart');
   await settle();await settle();
   assert.equal(await p.locator('.swarm[data-swarm="task_checkout-page"] .hc.canceled').count(),gone21.length,'the ash outline stays');
   assert.equal(await p.evaluate(()=>document.querySelectorAll('canvas.burn, .swarm .burning').length),0,'nothing is left of the burn');
   await p.screenshot({path:path.join(dir,`menubar-swarm-canceled-${colorScheme}.png`)});
   await show(sw);await settle();
   // A card burns in its place in the hand, also one whose new place is past the six shown; then the hand reorders.
   for(const [id,at] of [['checkout-page',2],['big-port',2]]){
    const one=clone(sw),s=swarmOf(one,'task_'+id).swarms[0],m=s.members[at],place=()=>p.evaluate(t=>{const c=document.querySelector(`.hc[data-task="${t}"]`),h=c?.closest('.hand').getBoundingClientRect();return c&&{x:c.getBoundingClientRect().left-h.left,burns:c.querySelectorAll('canvas.burn').length};},m.taskId);
    Object.assign(m,{state:'canceled',status:'idle',card:withFace(m.card,'canceled')});for(const w of one.presentation.repositories.flatMap(r=>r.workspaces))w.agents=(w.agents||[]).filter(a=>a.handle!==m.handle);one.presentation.canceled=[m.taskId];
    const was=await place();await show(one);const now=await place();
    assert.ok(was&&now&&now.burns===1&&Math.abs(now.x-was.x)<.5,id+': the card burns where it was: '+JSON.stringify([was,now]));assert.equal(await p.locator('canvas.burn').count(),1);
    await settle();await settle();const last=await place();
    assert.ok(id==='big-port'?!last:last.x>was.x&&!last.burns,id+': after the burn it takes its place: '+JSON.stringify(last));
    assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('.hc,.swarm')].filter(n=>n.style.transform).length),0);await show(sw);await settle();}
   // On a stale or cut read the members show the ash at once: no burn.
   for(const [name,make] of [['stale',m=>({...m,stale:true})],['notShown',m=>({...m,status:{...m.status,notShown:{swarms:1},complete:false}})],['not complete',m=>({...m,status:{...m.status,complete:false}})],['not listed',m=>({...m,presentation:{...m.presentation,canceled:[]}})]]){
    await show(sw);await settle();await show(make(canc));
    assert.equal(await p.locator('canvas.burn').count(),0,name+': no swarm burn');
    assert.equal(await p.locator('.swarm[data-swarm="task_checkout-page"] .hc.canceled').count(),gone21.length,name+': the ash at once');await settle();}
   await show(sw);await settle();
   // Real ledgers' statuses (TestOwnerSwarmStatuses), shaped by the Go code. A new swarm is dealt from its caller's
   // logo in the Lobby; a later model or a close ends a turn, no later stage starts; a finished swarm that leaves is
   // gathered to the done pile (live, and at the popover's open), never on a stale or not complete read.
   const real=read('swarm-real.json');for(const m of Object.values(real))m.online=true;
   // A caller's single tasks and its swarm, each in its own directory outside every repository: one project, no Lobby.
   await show({...real.folders,here:'Mac mini'});await settle();await p.screenshot({path:path.join(dir,`menubar-swarm-folders-${colorScheme}.png`)});
   assert.equal(await p.locator('section.other').count(),0,'nothing in the Lobby');
   assert.equal(await p.locator('.project .agent + .swarm-card').count(),1,'the swarm is under its caller\'s row');
   assert.equal(await p.locator('.project .bcard:not(.swarm-card)').count(),4,'the tasks are cards of the project');
   const noSwarm=clone(real.working);noSwarm.presentation.repositories=noSwarm.presentation.repositories.filter(r=>!(r.workspaces||[]).some(w=>w.swarms?.length));
   await show(noSwarm);await settle();await show(real.working);
   assert.equal(await p.evaluate(()=>[...document.querySelectorAll('.fx .cj-fly')].filter(f=>f.dataset.deal).length),3,'three members dealt from the Lobby caller');await settle();
   const fin=real.working.presentation.repositories.flatMap(r=>r.workspaces||[]).flatMap(w=>w.swarms||[])[0].members.find(m=>m.finalizer).taskId;
   const finTurn=()=>p.evaluate(t=>anims.filter(a=>/^hc /.test(a.cls)&&a.own===t&&a.d!==300).map(a=>a.d),fin); // not its glide to a new place (300 ms)
   await p.evaluate(([a,b])=>{anims.length=0;window.cuejackUpdate(a);window.cuejackUpdate(b);},[real.published,real.accepted]);await settle();
   assert.ok(!(await finTurn()).includes(140),'a newer model ends the turn: no second half on the outgoing hand');
   await show(real.working);await settle();await show(real.published);await p.evaluate(()=>window.cuejackShown(false));await settle();
   assert.deepEqual(await finTurn(),[120],'a close ends the turn');await p.evaluate(()=>window.cuejackShown(true));await settle();
   const flown=()=>p.evaluate(()=>[anims.filter(a=>a.gather).length,anims.filter(a=>a.cls==='pile').length]);
   // Live: the published swarm is accepted while Home shows.
   await show(real.published);await settle();await show(real.accepted);
   assert.equal(await p.locator('.fx .hc').count(),3,'its three cards fly to the pile');assert.equal(await p.locator('.swarm[inert]').count(),1,'its row leaves');
   await settle();assert.deepEqual(await flown(),[3,1],'three flights, one give');assert.equal(await p.locator('.swarm').count(),0);assert.match(await p.locator('#now').innerText(),/\b1 done today/);
   // At the popover's open: the row left while it was closed.
   await show(real.published);await settle();await p.evaluate(()=>window.cuejackShown(false));await show(real.accepted);
   await p.evaluate(()=>{anims.length=0;window.cuejackShown(true);});assert.equal(await p.locator('.fx .hc').count(),3,'gathered at the open');await settle();assert.equal(await p.locator('.swarm').count(),0);
   // Every placement (a worktree's card, a repository directory with no card of its own, the Lobby) gathers live, at
   // the popover's open and back from a page: from the hand cards Home last showed, not from the old container.
   for(const [place,pub,acc] of [['worktree',real.published,real.accepted],['directory',real['dir-published'],real['dir-accepted']],['lobby',real['lobby-published'],real['lobby-accepted']]]){
    await show(pub);await settle();assert.equal(await p.locator('.swarm .hand .hc').count(),3,place+': the hand shows');await show(acc);await settle();
    assert.deepEqual(await flown(),[3,1],place+': live');assert.equal(await p.locator('.swarm').count(),0,place+': the row left');
    await show(pub);await settle();await p.evaluate(()=>window.cuejackShown(false));await show(acc);
    await p.evaluate(()=>{anims.length=0;window.cuejackShown(true);});await settle();assert.deepEqual(await flown(),[3,1],place+': at the open');
    await show(pub);await settle();await show({...pub,detail:read('task.json')});await settle();assert.equal(await p.locator('.swarm').count(),0,place+': a page');
    await show(acc);await settle();assert.deepEqual(await flown(),[3,1],place+': back from a page');}
   // The gather flies the settled hand: after a deal (Home first sees the swarm published) and after a turn (working,
   // then published), each clone is visible, with the card's face, its size and in its place (its center: the arc
   // starts tilted), all three of them.
   const hand=()=>p.evaluate(()=>[...document.querySelectorAll('.swarm .hand .hc')].map(c=>{const r=c.getBoundingClientRect();return {cls:c.querySelector('.card-art').outerHTML,x:r.left+r.width/2,y:r.top+r.height/2,w:r.width};}));
   const clones=()=>p.evaluate(()=>{document.getAnimations().forEach(a=>{if(!(a instanceof CSSAnimation)){a.pause();a.currentTime=0;}});return [...document.querySelectorAll('.fx .hc')].map(c=>{const r=c.getBoundingClientRect(),st=getComputedStyle(c);return {cls:c.querySelector('.card-art').outerHTML,x:r.left+r.width/2,y:r.top+r.height/2,w:parseFloat(st.width),shown:st.visibility==='visible'&&st.display!=='none'};});});
   for(const [place,first,pub,acc] of [['worktree',real.accepted,real.published,real.accepted],['directory',real['dir-accepted'],real['dir-published'],real['dir-accepted']],['lobby',real['lobby-accepted'],real['lobby-published'],real['lobby-accepted']],
     ['worktree turn',real.working,real.published,real.accepted],['directory turn',real['dir-working'],real['dir-published'],real['dir-accepted']],['lobby turn',real['lobby-working'],real['lobby-published'],real['lobby-accepted']]]){
    await show(first);await settle();await show(pub);await settle();const was=await hand();await show(acc);const fly=await clones();await settle();
    assert.ok(was.length===3&&fly.length===3&&fly.every((f,i)=>f.shown&&f.cls===was[i].cls&&Math.abs(f.x-was[i].x)<1&&Math.abs(f.y-was[i].y)<1&&Math.abs(f.w-was[i].w)<.5),place+': the settled hand flies: '+JSON.stringify({was,fly}));}
   // Not on a read that is not current, nor on one that is not complete.
   for(const [what,m] of [['stale',{...clone(real.accepted),statusRead:false,stale:true,lastRead:'2026-12-16T10:00:00Z'}],['cut',{...clone(real.accepted),status:{...real.accepted.status,notShown:{swarms:1},complete:false}}],['not complete',{...clone(real.accepted),status:{...real.accepted.status,complete:false}}]]){
    await show(real.published);await settle();await show(m);assert.equal(await p.locator('.fx .hc').count(),0,'no gather on a '+what+' read');await settle();
    await show(real.accepted);assert.equal(await p.locator('.fx .hc').count(),0,'nor at the next current read: '+what);await settle();}
   // Review on a member row of the roster opens its card, focused and in view: the caller's approval (a quiet
   // pill, a card Review adds) and the owner's (a gold pill, a card the list has), also while delivery is held.
   for(const [scene,pill,card] of [['directory','quiet','review'],['directory','needs','need'],['held','needs','need']]){
    await show(real[scene]);await settle();await p.locator('.swarm .swchev').first().click();
    await p.locator(`.swarm .list button.pill.${pill}`,{hasText:/^Review$/}).first().click();
    const opened=await p.evaluate(()=>{const c=document.activeElement,m=document.getElementById('main').getBoundingClientRect(),r=c?.getBoundingClientRect();return {cls:c?.className,top:r?.top,mainTop:m.top,mainBottom:m.bottom};});
    assert.ok(opened.cls==='card '+card&&opened.top>=opened.mainTop-1&&opened.top<opened.mainBottom-40,scene+' '+pill+' Review opens its card: '+JSON.stringify(opened));
    await p.locator('.swarm .swchev').first().click();await p.evaluate(()=>document.activeElement?.blur());}
   // Two finished swarms leave in one render: six cards fly, the pile gives once.
   {const two=clone(sw);for(const id of ['task_pay-form','task_checkout-page'])Object.assign(swarmOf(two,id).swarms[0],{state:'completed',report:true});
    const none=clone(two);for(const id of ['task_pay-form','task_checkout-page'])swarmOf(none,id).swarms=[];
    await show(two);await settle();await show(none);await settle();assert.deepEqual(await flown(),[6,1],'six cards, one give');
    // The gather plays one of three ways, picked once per gather and shared by its cards; each
    // ends every card on the pile, and the pile gives once, when the last card lands (6 cards: direct 580 ms, the
    // stack 140 + 20 x 5 + 180 = 420 ms, the arcs 50 x 5 + 300 = 550 ms; then 180 ms). Math.random answers a varying
    // sequence and counts its calls; the update, the capture, the seek and the finish run in one browser turn, so no
    // flight ends before it is read. Under Reduce Motion each way is only the 120 ms fade where the card was, and the
    // pile does not give.
    const gatherTurn=(m,seq)=>p.evaluate(([m,seq])=>{let calls=0;const real=Math.random;Math.random=()=>seq[calls++%seq.length];anims.length=0;
     try{window.cuejackUpdate(m);}finally{Math.random=real;}
     const mine=document.getAnimations().filter(a=>!(a instanceof CSSAnimation));mine.forEach(a=>a.pause());
     const flies=[...document.querySelectorAll('.fx .hc')],fa=flies.map(f=>f.getAnimations()[0]),pile=document.querySelector('#now .pile').getBoundingClientRect(),px=pile.left+pile.width/2,py=pile.top+pile.height/2;
     const center=f=>{const b=f.getBoundingClientRect();return [b.left+b.width/2,b.top+b.height/2];};
     const keys=fa.map(a=>a.effect.getKeyframes().map(k=>({opacity:k.opacity===undefined?undefined:+k.opacity,transform:k.transform})));
     const timing=fa.map(a=>({d:a.effect.getTiming().duration,end:a.effect.getComputedTiming().endTime}));
     fa.forEach(a=>{a.currentTime=a.effect.getComputedTiming().endTime-0.01;});
     const off=flies.map(f=>{const [x,y]=center(f);return Math.round(Math.max(Math.abs(x-px),Math.abs(y-py)));});
     const out={calls,kinds:[...new Set(flies.map(f=>f.dataset.gather))],n:flies.length,last:Math.round(Math.max(0,...timing.map(t=>t.end))),off,timing,keys,
      gives:anims.filter(a=>a.cls==='pile').map(a=>[a.d,a.delay])};
     mine.forEach(a=>{try{a.finish();}catch{a.cancel();}});return out;},[m,seq]);
    for(const [k,seq,last] of [['direct',[.1,.9,.5],580],['stack',[.5,.1,.9],420],['arc',[.9,.5,.1],550]]){
     await show(two);await settle();const got=await gatherTurn(none,seq);
     assert.ok(got.calls===1&&got.n===6&&JSON.stringify(got.kinds)===JSON.stringify([k]),k+': one pick for the gather, every card the same: '+JSON.stringify({calls:got.calls,n:got.n,kinds:got.kinds}));
     assert.ok(got.off.every(d=>d<=5),k+' ends every card on the pile: '+JSON.stringify(got.off));
     assert.ok(got.last===last&&JSON.stringify(got.gives)===JSON.stringify([[180,last]]),k+': one give as the last card lands: '+JSON.stringify({last:got.last,gives:got.gives}));
     await settle();assert.equal(await p.evaluate(()=>document.querySelectorAll('.fx .hc').length),0,k+': nothing is left');
     await p.emulateMedia({reducedMotion:'reduce'});await show(two);await settle();const rm=await gatherTurn(none,seq);await settle();
     assert.ok(rm.n===6&&rm.gives.length===0&&rm.timing.every(t=>t.d===120)&&rm.keys.every(f=>f.length===2&&f[0].opacity===1&&f[1].opacity===0&&!f.some(x=>x.transform&&x.transform!=='none'))&&rm.off.some(d=>d>5),
      k+' under Reduce Motion: the fade where the card was, no give: '+JSON.stringify({n:rm.n,gives:rm.gives,timing:rm.timing,keys:rm.keys,off:rm.off}));
     await p.emulateMedia({reducedMotion:'no-preference'});}}
   // Under Reduce Motion each of these is a 120 ms fade.
   await p.emulateMedia({reducedMotion:'reduce'});await show(real.published);await settle();await show(real.accepted);await settle();
   assert.ok(await p.evaluate(()=>anims.length>0&&anims.every(a=>a.d===120)),'only fades: '+JSON.stringify(await p.evaluate(()=>anims)));
   // The strip fits 380 px with large figures and a Mac it does not count.
   {const wide=clone(sw);wide.status.doneToday=123;wide.tokens={...wide.tokens,today:{...wide.tokens.today,compact:'123.4M'}};wide.machines=[{machineId:'m_peer',name:'MacBook Pro',stale:true,line:'last seen 5m ago',tree:{repositories:[],other:[],connected:[]}}];
    await p.evaluate(m=>{window.cuejackBusy(false);const {action,seq,...asked}=calls.filter(x=>x.action==='tokens').at(-1)||{};m.tokens.seq=seq;m.tokens.asked=asked;window.cuejackUpdate(m);},wide);
    const fit=await p.evaluate(()=>{const n=document.getElementById('now'),c=n.querySelector(':scope>svg:last-child').getBoundingClientRect(),g=n.querySelector('.grow');return {text:n.innerText.replace(/\s+/g,' '),over:n.scrollWidth-n.clientWidth,chev:c.right,cut:g.scrollWidth>g.clientWidth+1,away:!!n.querySelector('.away')};});
    assert.ok(fit.over<=0&&fit.chev<=380&&!fit.cut&&fit.away&&/123 done today/.test(fit.text)&&/123\.4M tokens/.test(fit.text),'the strip fits: '+JSON.stringify(fit));}
   await p.evaluate(()=>window.cuejackShown(false));await p.emulateMedia({reducedMotion:null});}
  await p.evaluate(m=>window.cuejackUpdate(m),home);
  const states=read('states.json');states.online=true;
  await p.evaluate(m=>window.cuejackUpdate(m),states);
  // A turn without a report has caution words beside its back, readable on the row's surface.
  {const stall=await p.evaluate(()=>{const n=document.querySelector('.trow .tk.stall'),probe=document.createElement('i');probe.style.color='var(--caution)';document.body.append(probe);const want=getComputedStyle(probe).color;probe.remove();return {got:getComputedStyle(n.parentElement.querySelector('.tline')).color,want,label:n.getAttribute('aria-label')};});
   assert.equal(stall.got,stall.want,'the words of a turn without a report');assert.equal(stall.label,'Claude Code task, ended its turn without a report');assert.deepEqual(await lowContrast(p,'.trow'),[],'the rows\' words');}
  // A result's word stays whole beside a line that a button cuts.
  {const m=JSON.parse(JSON.stringify(states)),r=m.presentation.repositories.flatMap(r=>r.workspaces).flatMap(w=>w.card?.rows||[]).find(r=>r.taskId==='s5');Object.assign(r,{line:'Status unknown, a resolution waits',need:needFor('approval','apr_s5','Run make')});await p.evaluate(m=>window.cuejackUpdate(m),m);
   const fit=await p.evaluate(()=>{const n=document.querySelector('.trow[data-task="s5"]'),x=q=>n.querySelector(q).getBoundingClientRect(),c=x('.chip');return {whole:c.left>=x('.tline').right-.5&&c.right<=x('.tacts').left,cut:n.querySelector('.tline').scrollWidth>n.querySelector('.tline').clientWidth,h:n.offsetHeight};});
   assert.deepEqual(fit,{whole:true,cut:true,h:24},'the chip beside a cut line');await p.evaluate(m=>window.cuejackUpdate(m),states);}
  // The open ask.
  assert.equal(await p.locator('.trow.waits .tline').filter({hasText:/^Asked 1[2-3]m ago$/}).count(),1);
  await p.screenshot({path:path.join(dir,`menubar-home-states-${colorScheme}.png`)});
  // Review in a 380 by 620 popover scrolled to its end, for a card the list already has (an owner-only
  // approval) and for one that Review adds.
  await p.setViewportSize({width:380,height:620});
  for(const listed of [true,false]){
   const m=JSON.parse(JSON.stringify(states));if(!listed)m.needs=m.needs.filter(n=>n.kind!=='approval');
   // More rows above the approval's card row, so the list scrolls well past its top.
   await p.evaluate(m=>window.cuejackUpdate(m),m);
   await p.evaluate(()=>{const main=document.getElementById('main');main.scrollTop=main.scrollHeight;});
   const before=await p.evaluate(()=>({top:document.getElementById('main').scrollTop,calls:calls.length,cards:document.querySelectorAll('.card.need[tabindex]').length}));
   assert.ok(before.top>40,'the list is scrolled: '+JSON.stringify(before));
   await p.locator('.tacts button',{hasText:/^Review$/}).click();
   const after=await p.evaluate(()=>{const main=document.getElementById('main').getBoundingClientRect(),card=document.querySelector('.card.need[tabindex]'),r=card?.getBoundingClientRect();
    return {found:!!card,focused:document.activeElement===card,top:r?.top,bottom:r?.bottom,mainTop:main.top,mainBottom:main.bottom,calls:calls.length,approvalCards:[...document.querySelectorAll('.card.need')].filter(c=>c.textContent.includes('approval')).length};});
   assert.ok(after.found&&after.focused,'the card has the focus (listed '+listed+'): '+JSON.stringify(after));
   assert.ok(after.top>=after.mainTop-1&&after.top<after.mainBottom-40,'the card is in the viewport (listed '+listed+'): '+JSON.stringify(after));
   assert.equal(after.calls,before.calls,'Review sends nothing');assert.equal(after.approvalCards,1,'one card of the approval');
   if(!listed)await p.screenshot({path:path.join(dir,`menubar-review-${colorScheme}.png`)});
   await p.locator('.card.need[tabindex] button',{hasText:/^Allow once$/}).click();
   assert.equal(await p.evaluate(()=>calls.at(-1).action),'approve','the option asks Go');
  }
  await p.setViewportSize({width:380,height:980});
  await p.evaluate(m=>window.cuejackUpdate(m),{...home,detail:read('task.json')});
  assert.ok(await p.getByText('This task',{exact:true}).count());
  await p.getByText(/^Plan · 4\/6/).click();
  await p.screenshot({path:path.join(dir,`menubar-task-${colorScheme}.png`)});
  assert.deepEqual(await lowContrast(p,'#main .chainlist, #main .chip'),[],'the task page\'s chain and NOGO chips');
  assert.ok(await p.locator('#main .chip.nogo').count()>0,'the chain has a NOGO');
  await p.getByRole('button',{name:'Stop task',exact:true}).click();
  assert.deepEqual(await p.evaluate(()=>calls.at(-1)),{action:'task-stop',id:'task_m5',generation:1});
  await c.close();
 }));
 // Every state's card at 1x and 2x: its face is the state's, 18 x 24 in a 24 px row, with crops at both scales.
 for(const dpr of [1,2]){const c=await browser.newContext({viewport:{width:380,height:980},deviceScaleFactor:dpr,colorScheme:'dark'}),p=await c.newPage();
  p.on('pageerror',e=>{throw e});await p.clock.setFixedTime(new Date(read('clock.json').now));
  await p.addInitScript(()=>{window.webkit={messageHandlers:{cuejack:{postMessage(){}}}}});
  await p.goto(pageURL);const seen=new Set();
  for(const f of ['home.json','states.json']){const m=read(f);m.online=true;await p.evaluate(m=>window.cuejackUpdate(m),m);
   for(const e of await p.evaluate(()=>[...document.querySelectorAll('.trow .tk')].map(n=>({st:n.dataset.st,face:n.firstChild.dataset.face,w:n.offsetWidth,h:n.offsetHeight,row:n.closest('.trow').offsetHeight})))){seen.add(e.st+' '+e.face);
    assert.deepEqual([e.w,e.h,e.row],[18,24,24],`dpr ${dpr}: a row and its card: `+JSON.stringify(e));}}
  for(const want of ['live working','live silent','rest queued','rest resting','needs approval','needs question','needs uncertain','stall back','done go'])assert.ok(seen.has(want),want+' is not among the card states: '+[...seen]);
  await p.locator('#main').screenshot({path:path.join(dir,`menubar-cards-${dpr}x.png`)});
  await c.close();}
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
