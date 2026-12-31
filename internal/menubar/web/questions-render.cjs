// The question card in the actual embedded page: its checks and its captures, over the Home model of
// TestHomeFixture. No GUI, daemon, harness or network.
// node questions-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR   (DIR has home.json and clock.json)
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url,{withFace,needFor}=require('./test-cards.cjs');
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS DIR');
const {chromium}=require(pw),read=f=>JSON.parse(fs.readFileSync(path.join(dir,f)));
const now=Date.parse(read('clock.json').now),base=read('home.json');base.online=true;base.machines=[];
function rows(v,out=[]){if(Array.isArray(v))v.forEach(x=>rows(x,out));else if(v&&typeof v==='object'){if(v.taskId&&v.nickname&&'line'in v)out.push(v);Object.values(v).forEach(x=>rows(x,out));}return out;}
// The executors' nicknames, from the model: a change of the list changes them.
const [M5,POC]=['task_m5','task_poc'].map(id=>rows(base.presentation).find(r=>r.taskId===id).nickname);
// Forms as Go gives them: controls by position.
const T=(label,o={})=>({kind:'text',label,...o}),one=(label,labels,o={})=>({kind:'one',label,choices:labels.map(l=>Array.isArray(l)?{label:l[0],description:l[1]}:{label:l}),...o});
const OTHER=T('Other',{description:'Type your own answer, or add a note to the option you chose above (optional).'});
const q=(id,message,controls,o={})=>({id,taskId:'task_m5',message,controls,owner:true,state:'open',...o});
const DB=o=>q('db','Which database should the demo use?',[one('Database',[['SQLite','One file. Nothing to install.'],['Postgres','The same as in production.'],['No database','The data stays in memory.']]),OTHER],o);
const PORT=o=>q('port','Port 7000 is in use. Which port do I use?',[{kind:'number',label:'Port',required:true,limits:'1024 to 65535'}],o);
const TEXT=o=>q('why','What went wrong in the demo on Friday?',[{kind:'text'}],o);
const RELEASE=o=>q('rel','I need the details of the release.',[T('Version',{required:true,text:'0.9.0-beta.4'}),one('Channel',['Beta','Stable'],{required:true}),
 {...one('Checks',['Unit tests','Race tests','iOS simulator']),kind:'several',limits:'Pick at most 2',empty:true,picks:[0]},{...one('Tell the testers',['Yes','No']),kind:'yesno'},{kind:'date',label:'Release date'},T('Release notes',{description:'One line for each change.'})],o);
const REGIONS=one('Region',['us-east-1','us-east-2','us-west-1','us-west-2','ca-central-1','eu-west-1','eu-west-2','eu-central-1','ap-east-1','sa-east-1'],{required:true});
const REGION=o=>q('reg','Which region do I deploy the staging server to?',[REGIONS],o);
const SECRET=o=>q('sec','I need access to the package registry.',[T('User'),{kind:'secret',label:'Password'},T('API key',{namedSecret:true})],o);
const APPROVAL={kind:'approval',id:'ap1',taskId:'task_rb',summary:'Run a command',detail:'npm install --save-dev vitest',options:[{optionId:'a',kind:'allow_once'},{optionId:'b',name:'Always allow',kind:'allow_always'},{optionId:'c',kind:'reject_once'}]};
// A model with these cards: an owner's question that waits is a need, one that left the list (gone) is only a card.
function model(cards,o={}){let m=structuredClone(base),waits=cards.filter(c=>c.kind||c.owner&&!c.gone);m.questions=cards.filter(c=>c.state);m.needs=waits.map(c=>c.state?{kind:'question',mode:'form',id:c.id,taskId:c.taskId,summary:c.message}:c);m.needCount=waits.length;m.icon='needs-you';m.status.questions=cards.filter(c=>c.state&&!c.gone).map(c=>({questionId:c.id,taskId:c.taskId,mode:'form',createdAt:new Date(now-120000).toISOString()}));
 for(const n of [...cards.filter(c=>!c.gone),...(o.rows||[])]){let r=rows(m.presentation).find(r=>r.taskId===n.taskId),approval=n.kind==='approval',own=approval||n.owner;if(r)Object.assign(r,{kind:'needs-you',line:n.message||n.summary,need:needFor(approval?'approval':'question',n.id,n.message||n.summary,own?'owner':'caller',r.card),card:withFace(r.card,approval?'approval':own?'question':'query')});}
 delete o.rows;return Object.assign(m,o);}
(async()=>{const browser=await chromium.launch({headless:true,executablePath});
 async function page(colorScheme,height=720){const c=await browser.newContext({viewport:{width:380,height},colorScheme,reducedMotion:'reduce'}),p=await c.newPage();p.on('pageerror',e=>{throw e;});await p.clock.install({time:now});
  await p.addInitScript(()=>{window.raw=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){raw.push(s);}}}};});await p.goto(pageURL);await p.evaluate(()=>cuejackShown(true));
  p.set=(...a)=>p.evaluate(m=>cuejackUpdate(m),model(...a));p.sent=()=>p.evaluate(()=>raw.map(s=>({raw:s,...JSON.parse(s)})).filter(m=>/^question/.test(m.action)));p.back=()=>p.evaluate(()=>{cuejackBusy(true);cuejackBusy(false);});p.last=async()=>(await p.sent()).at(-1);
  p.shot=async name=>{await p.waitForTimeout(400);return p.screenshot({path:path.join(dir,`menubar-question-${name}${colorScheme==='light'?'-light':''}.png`)});};return p;}
 const card=(p,t)=>p.locator('.card.question',{hasText:t}),send=c=>c.getByRole('button',{name:'Send',exact:true});
 try{
  {// The island's ear opens Home at the first need that Go counts, ringed, its top in view, of every kind; the ring stays over refreshes while Go counts it.
   const p=await page('dark'),ringed=()=>p.evaluate(()=>{let c=document.activeElement,m=document.getElementById('main'),r=c.getBoundingClientRect(),v=m.getBoundingClientRect();return c===document.body||!m.contains(c)?null:{k:c.dataset.k||c.dataset.ring||c.tagName,seen:r.top>=v.top+2&&r.top<v.bottom-40,ring:getComputedStyle(c).outlineStyle};}),
    ear=()=>p.evaluate(()=>{raw.length=0;cuejackShown(false);cuejackShown(true,true);}),tail=()=>p.evaluate(()=>{let m=document.getElementById('main');m.scrollTop=m.scrollHeight;}),acts=()=>p.evaluate(()=>raw.map(s=>JSON.parse(s).action)),busy=v=>p.evaluate(v=>cuejackBusy(v),v),
    END={kind:'resolve',id:'task_rb',taskId:'task_rb',summary:'Fix it'},LINK={kind:'question',mode:'url',id:'lnk',taskId:'task_rb',summary:'Sign in',url:'https://example.com'},K7={connections:[{code:'K7',client:'ChatGPT'}]},KEY={relayKeys:[{id:'req_1',name:'iPhone',fingerprint:'ab',key:'k'}]},
    peer=(o={})=>({machineId:'m_peer',name:'MacBook Pro',needCount:1,needs:[{kind:'approval',id:'far',taskId:'t9',summary:'Push the branch'}],...o}),
    // counted is Go's (TestCountedNeedsInHomesOrder).
    put=(cards,o={})=>{let m=model(cards);Object.assign(m.status,o.status);if(o.machines)m.machines=o.machines;m.detail=o.detail;m.kept=o.kept;m.counted=[...m.needs,...(m.status.connections||[]).map(c=>({kind:'connection',id:c.code})),...m.machines.flatMap(x=>(x.needs||[]).map(n=>({source:x.machineId,kind:n.kind,id:n.id})))].map(({source,kind,id})=>({source,kind,id}));return p.evaluate(m=>cuejackUpdate(m),m);};
   for(const [what,cards,o,want] of [['an approval',[APPROVAL,DB()],{},'n:approval:ap1'],['a form',[DB(),APPROVAL],{},'n:question:db'],['a link',[LINK],{},'n:question:lnk'],['an unknown end',[END,APPROVAL],{},'n:resolve:task_rb'],
    ['a connection',[],{status:K7},'n:connection:K7'],['another Mac',[],{machines:[peer()]},'m_peer:approval:far'],['past a question that its caller decides',[TEXT({owner:false}),APPROVAL],{},'n:approval:ap1'],
    ['past a form that left the list',[DB({gone:true,state:'unread'})],{status:K7},'n:connection:K7'],['past a relay key',[],{status:{...K7,...KEY}},'n:connection:K7'],
    ['a tall form',[RELEASE()],{},'n:question:rel'],['a tall approval',[{...APPROVAL,detail:'file_name\n'.repeat(50).trim()}],{},'n:approval:ap1']]){
    await put([],{machines:o.machines});await put(cards,o);await tail();await ear();assert.deepEqual(await ringed(),{k:want,seen:true,ring:'solid'},what);
    if(what==='a tall form'){await p.waitForTimeout(300);await p.screenshot({path:path.join(dir,'menubar-ear-tall.png')});}
    await tail();const at=await p.evaluate(()=>document.getElementById('main').scrollTop);await put(cards,{...o,status:{...o.status,doneToday:7}});assert.equal((await ringed())?.k,want,what+': a refresh takes the ring');
    assert.equal(await p.evaluate(()=>document.getElementById('main').scrollTop),at,what+': a refresh scrolls');
    await p.evaluate(()=>cuejackShown(false));assert.equal(await ringed(),null,what+': the ring outlives the close');}
   await put([APPROVAL,DB()]);await ear();await p.waitForTimeout(300);await p.screenshot({path:path.join(dir,'menubar-ear-need.png')});
   // An answer that is recorded is no need for Go at once: its receipt stays in its place while Go has it, and the ear rings what waits.
   await put([DB(),PORT()],{status:K7});await put([DB(),PORT({gone:true,state:'sent',declined:true})],{status:K7});const order=()=>p.evaluate(()=>[...document.getElementById('main').children].filter(c=>c.classList.contains('need')&&!c.inert).map(c=>c.dataset.k||c.dataset.ring));
   assert.deepEqual(await order(),['n:question:db','n:question:port','n:connection:K7']);await p.clock.runFor(3000);await put([PORT({gone:true,state:'sent',declined:true})],{status:K7});assert.deepEqual(await order(),['n:question:port','n:connection:K7'],'the receipt left');
   await ear();assert.equal((await ringed())?.k,'n:connection:K7');await put([],{status:K7});assert.deepEqual(await order(),['n:connection:K7'],'the receipt stays without its question');
   // The ring goes when Go no longer counts the need, also when its card stays.
   await put([DB()]);await ear();await put([DB({gone:true,state:'unread'})]);assert.equal(await card(p,'Which database').count(),1);assert.equal(await ringed(),null);
   // A relay key alone is not counted: nothing is ringed.
   await put([],{status:KEY});await ear();assert.equal(await ringed(),null);
   // A Mac that the filter hides shows again for its need; with a need of this Mac the filter stays.
   const hide=()=>p.evaluate(()=>{chosen=new Set(['']);render();});await put([],{machines:[peer()]});await hide();await put([],{machines:[peer()],status:KEY});await ear();assert.equal((await ringed())?.k,'m_peer:approval:far');
   await put([APPROVAL],{machines:[peer()]});await hide();await ear();assert.deepEqual(await p.evaluate(()=>[...chosen]),['']);
   // A long name of the Mac leaves room for what it asks.
   await put([],{machines:[peer({name:'工'.repeat(40)})]});await ear();assert.ok((await p.locator('.need-summary').boundingBox()).width>120,'no room for the summary');
   // The question it opens on shows its form, also when another one was open.
   await put([DB(),PORT()]);await card(p,'Port 7000').getByRole('button',{name:/^Answer/}).click();await ear();assert.equal((await ringed()).k,'n:question:db');assert.equal(await card(p,'Which database').locator('.qf').count(),1);
   // Answered in the meantime: Home, nothing ringed, no error.
   await put([]);await ear();assert.equal(await ringed(),null);assert.equal(await p.locator('#error').innerText(),'');
   // Home is the choice from the click on. A page that Go still has, or reads as the popover opens, does not show; its dismissal waits
   // for the action under way and goes before the tokens, one action at a time.
   const detail=read('task.json'),home=async what=>{assert.equal(await p.locator('.task-page').count(),0,what+': a page replaces Home');assert.equal((await ringed())?.k,'n:approval:ap1',what);},
    show=async()=>{await busy(false);await put([APPROVAL]);await p.evaluate(()=>cuejackShown(true,false));await busy(false);await p.locator('.need').getByRole('button',{name:'Show task'}).click();assert.equal((await acts()).at(-1),'task');await busy(true);},opens=async()=>{await show();await put([APPROVAL],{detail});await busy(false);assert.ok(await p.locator('.task-page').count(),'the page that the owner opened');},
    dismissed=async what=>{assert.deepEqual(await acts(),['dismiss'],what);await busy(true);await put([APPROVAL]);assert.deepEqual(await acts(),['dismiss'],what);await busy(false);assert.deepEqual(await acts(),['dismiss','tokens'],what);await home(what);await busy(false);};
   await opens();await ear();await put([APPROVAL],{detail});await home('a page that shows');await dismissed('a page that shows');
   await show();await ear();await home('the task is read');assert.deepEqual(await acts(),[]);await put([APPROVAL],{detail});assert.deepEqual(await acts(),[]);await put([APPROVAL],{detail});await busy(false);await home('the task was read');await dismissed('the task is read');
   await show();await put([APPROVAL],{detail});await ear();await home('its poll');assert.deepEqual(await acts(),[]);await put([APPROVAL],{detail});await busy(false);await home('after its poll');await dismissed('its poll');
   await ear();await busy(false);await put([APPROVAL],{kept:{workspaceId:'w',failed:true}});assert.equal(await p.evaluate(()=>model.kept),null,'a late kept result');await busy(false);
   assert.ok((await acts()).includes('dismiss'));await busy(true);await put([APPROVAL]);await busy(false);
   // Refused all the same, or posted as the popover closes: it goes again.
   await opens();await ear();assert.deepEqual(await acts(),['dismiss']);await p.evaluate(()=>cuejackError('wait for the current action'));await put([APPROVAL],{detail});await busy(false);assert.deepEqual(await acts(),['dismiss','dismiss']);await home('a refused dismissal');
   await p.evaluate(()=>{cuejackShown(false);cuejackShown(true,false);});assert.deepEqual((await acts()).slice(2),['dismiss']);await put([APPROVAL]);await busy(false);
   // A page that the owner opens then is his choice.
   await ear();await opens();await put([APPROVAL]);
   await p.evaluate(()=>openTab('settings'));await ear();assert.equal((await ringed())?.k,'n:approval:ap1');
   // The icon opens the page as it was.
   await p.evaluate(()=>{openTab('settings');cuejackShown(false);cuejackShown(true,false);});assert.equal(await p.evaluate(()=>tab),'settings');}
  {// Pick, then Send; a refresh and the popover's closing keep everything typed.
   const p=await page('dark');await p.set([DB()]);const c=card(p,'Which database');assert.equal(await send(c).isDisabled(),true,'nothing is chosen for the owner');
   await c.getByText('SQLite').click();assert.equal((await p.sent()).length,0,'a pick never sends');await p.keyboard.press('ArrowDown');assert.equal(await c.getByRole('radio',{name:'Postgres'}).isChecked(),true);
   await c.locator('textarea').click();await p.keyboard.type('a note');await p.keyboard.press('Shift+Enter');await p.keyboard.type('two');await p.keyboard.press('ArrowLeft');
   const top=(await c.locator('textarea').boundingBox()).y;await p.set([APPROVAL,DB()]);const f=()=>p.evaluate(()=>[document.activeElement.value,document.activeElement.selectionStart]);
   assert.deepEqual(await f(),['a note\ntwo',9]);assert.ok(Math.abs((await c.locator('textarea').boundingBox()).y-top)<2||await p.evaluate(()=>{let m=document.getElementById('main');return m.scrollTop>=m.scrollHeight-m.clientHeight-1;}),'the field in use moved');
   assert.equal(await p.locator('main button.primary').count(),1);assert.equal(await p.locator('main button.primary').innerText(),'Allow once');
   await p.evaluate(()=>{cuejackShown(false);cuejackShown(true);});assert.equal(await c.locator('textarea').inputValue(),'a note\ntwo');
   // The Return that ends a composition does not send; a refresh waits for its end.
   await c.locator('textarea').focus();await p.evaluate(()=>{window.box=document.activeElement;box.dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}));});await p.set([DB()]);
   assert.equal(await p.evaluate(()=>box.isConnected),true,'a refresh broke the composition');await p.evaluate(()=>{box.dispatchEvent(new CompositionEvent('compositionend',{bubbles:true}));box.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',keyCode:229,bubbles:true}));});
   await p.clock.runFor(10);assert.equal(await p.evaluate(()=>box.isConnected),false,'the held refresh came');assert.equal((await p.sent()).length,0);
   const width=(await send(c).boundingBox()).width;await p.keyboard.press('Enter');let m=await p.last();assert.equal(m.action,'question-answer');assert.deepEqual(m.inputs,[{at:0,picks:[1]},{at:1,text:'a note\ntwo'}]);
   // Dropped on its way: the form is as it was. Go says that it is sending.
   assert.equal(await p.locator('.sending').count(),0);assert.equal(await p.evaluate(()=>document.querySelector('.qf').inert),true,'what was sent can still change');
   await p.keyboard.type('late');await p.keyboard.press('Enter');assert.equal((await p.sent()).length,1);assert.equal(await c.locator('textarea').inputValue(),'a note\ntwo');
   const free=()=>p.evaluate(()=>[document.querySelector('.qf').inert,document.activeElement.tagName]);await p.evaluate(()=>cuejackBusy(true));await p.evaluate(()=>cuejackBusy(false));assert.deepEqual(await free(),[false,'TEXTAREA'],'a send that came to nothing gives the form back');
   await p.keyboard.press('Enter');assert.equal((await free())[0],true);await p.evaluate(()=>cuejackError('wait for the current action'));assert.deepEqual(await free(),[false,'TEXTAREA'],'so does a refused one');
   await p.keyboard.press('Enter');await p.evaluate(()=>{cuejackShown(false);cuejackShown(true);});assert.equal((await free())[0],false,'and one that the closed window dropped');await c.locator('textarea').focus();await p.keyboard.press('Enter');assert.deepEqual((await p.last()).inputs,m.inputs);
   await p.set([DB({state:'sending'})]);
   assert.ok(Math.abs((await p.locator('.sending').boundingBox()).width-width)<.1,'Send changed its width');assert.equal(await p.evaluate(()=>document.querySelector('.qf').inert),true);await p.shot('sending');
   await p.set([DB({state:'unconfirmed',outcomes:1})]);assert.ok(await c.getByText('Not confirmed.').isVisible());await p.shot('unconfirmed');await p.keyboard.press('Enter');assert.deepEqual((await p.last()).inputs,m.inputs,'Return repeats the same answer');
   // Sent: it stays while Go has it, a second at least, and takes no answer.
   await p.set([DB({state:'sent'})]);const n=(await p.sent()).length;await p.shot('sent');await p.clock.runFor(3000);assert.ok(await p.locator('.card.sent').isVisible(),'an old list opens an answered question');assert.equal(await p.locator('.qf').count(),0);
   await p.set([]);assert.equal(await p.locator('.card.question:not([inert])').count(),0);assert.equal((await p.sent()).length,n);assert.equal(await p.evaluate(()=>answers.size),0);
   await p.set([PORT()]);await p.set([PORT({state:'sent'})]);await p.set([]);assert.ok(await p.locator('.card.sent').isVisible());await p.clock.runFor(1100);assert.equal(await p.locator('.card.question:not([inert])').count(),0);}
  {// Kinds: a default is filled in, a limit is said, text goes as typed, a refusal stands by its control.
   const p=await page('dark',980);await p.set([RELEASE()]);const c=card(p,'details of the release');assert.equal(await c.getByLabel('Version').inputValue(),'0.9.0-beta.4');assert.equal(await c.getByRole('checkbox',{name:'Unit tests'}).isChecked(),true);assert.ok(await c.getByText('Pick at most 2').isVisible());
   assert.equal(await c.getByRole('radio',{name:'No',exact:true}).isChecked(),false,'an untouched yes/no is no answer');assert.ok(await c.getByText('Still needed: Channel').isVisible());assert.equal(await send(c).isDisabled(),true);await p.shot('fields');
   await c.getByRole('radio',{name:'Beta'}).check();assert.equal(await c.locator('.qneed').isVisible(),false);await send(c).click();assert.deepEqual((await p.last()).inputs,[{at:1,picks:[0]}],'what he left alone is not sent as his');await p.back();
   // An optional choice clears, a required one does not; none of several is a choice.
   assert.equal(await c.getByRole('button',{name:/^Clear/}).count(),0);await c.getByRole('radio',{name:'No',exact:true}).check();await p.shot('clear');await c.getByRole('button',{name:'Clear Tell the testers'}).click();assert.equal(await c.getByRole('radio',{name:'No',exact:true}).isChecked(),false);
   await c.getByRole('checkbox',{name:'Unit tests'}).uncheck();await send(c).click();assert.deepEqual((await p.last()).inputs,[{at:1,picks:[0]},{at:3,picks:[]},{at:2,picks:[]}]);
   await p.set([PORT()]);const n=card(p,'Port 7000');assert.equal(await n.getByRole('textbox',{name:'Port'}).getAttribute('placeholder'),'1024 to 65535');await n.getByRole('textbox',{name:'Port'}).fill('9007199254740993');await p.keyboard.press('Enter');assert.deepEqual((await p.last()).inputs,[{at:0,text:'9007199254740993'}]);
   await p.set([PORT({outcomes:1,refused:{at:0,message:'give at most 65535'}})]);assert.equal(await n.locator('.qerr').innerText(),'Give at most 65535');assert.equal(await n.getByRole('textbox',{name:'Port'}).inputValue(),'9007199254740993');assert.equal(await p.evaluate(()=>document.activeElement.at),0);await p.shot('refused');
   // VoiceOver: the label, the refusal and the question are tied to their control.
   assert.deepEqual(await p.evaluate(()=>{let x=document.activeElement,words=a=>(x.getAttribute(a)||'').split(' ').map(i=>document.getElementById(i)?.textContent).join('|');return [words('aria-labelledby'),words('aria-describedby'),x.getAttribute('aria-invalid'),document.getElementById(x.closest('[role=group]').getAttribute('aria-labelledby')).textContent];}),['Port','Give at most 65535','true',M5+' · Port 7000 is in use. Which port do I use?']);
   await p.keyboard.type('x');assert.equal(await n.locator('.qerr').count(),0);assert.deepEqual(await p.evaluate(()=>[document.activeElement.getAttribute('aria-invalid'),document.activeElement.getAttribute('aria-describedby')]),[null,null],'VoiceOver still hears the error');
   // A free list that may be empty: left alone when it is required, or cleared, it is an answer. Limits too long for the box are said above it.
   await p.set([q('tags','Tags?',[{kind:'list',label:'Tags',empty:true,required:true}])]);assert.equal(await send(card(p,'Tags?')).isDisabled(),false);
   await p.set([q('tags2','More tags?',[{kind:'list',label:'Tags',empty:true,text:'a'}])]);const g=card(p,'More tags?');await g.getByRole('textbox',{name:'Tags'}).fill('');await send(g).click();assert.deepEqual((await p.last()).inputs,[{at:0,text:''}]);await p.back();
   await p.set([q('step','Step?',[{kind:'number',label:'Step',limits:'A whole number. Not checked by Cuejack: multipleOf 5'}])]);assert.ok(await card(p,'Step?').getByText('multipleOf 5').isVisible());
   // A form without fields takes an empty answer; one that cannot be shown has its commands.
   await p.set([q('go','Do I go on?',[])]);await send(card(p,'Do I go on')).click();assert.deepEqual((await p.last()).inputs,[]);
   await p.set([q('odd','Which one?',undefined,{commands:['cuejack question show que_5f2c81','cuejack question answer --question que_5f2c81 --reason Owner --field NAME=VALUE']})]);assert.ok(await p.getByText('This form cannot be answered here.').isVisible());assert.equal(await send(card(p,'Which one')).count(),0);assert.ok(await card(p,'Which one').getByRole('button',{name:'Decline'}).isVisible());await p.shot('terminal');}
  {// A date half typed is text like any other: it goes out as it stands, for Go to refuse, and a refresh keeps it.
   const p=await page('dark'),D=o=>q('when','When?',[{kind:'date',label:'Day'},T('Note')],o);await p.set([D()]);const c=card(p,'When?'),day=c.getByRole('textbox',{name:'Day'});assert.equal(await day.getAttribute('placeholder'),'YYYY-MM-DD');await c.getByRole('textbox',{name:'Note'}).fill('x');await day.click();await p.keyboard.type('2026-0');
   await p.set([D(),DB()]);assert.deepEqual(await p.evaluate(()=>[document.activeElement.value,document.activeElement.at]),['2026-0',0]);await send(c).click();assert.deepEqual((await p.last()).inputs,[{at:1,text:'x'},{at:0,text:'2026-0'}]);}
  {// The last click decides which card is open and has the focus, also while another is not read; a link has its own card.
   const p=await page('dark'),A=TEXT({taskId:'task_poc'}),B=DB({owner:false,state:'unread',controls:undefined});await p.set([A],{rows:[B]});await p.locator(`button.pill[aria-label="Answer ${M5}"]`).click();await p.set([A,B]);assert.ok(await card(p,'Which database').getByText('Not read').isVisible());
   await card(p,'What went wrong').getByRole('button',{name:'Answer '+POC}).click();assert.equal(await p.evaluate(()=>document.activeElement.dataset.q),'why/0');await p.set([A,DB({owner:false})]);assert.equal(await p.evaluate(()=>document.activeElement.dataset.q),'why/0','an earlier click took the focus');
   const link={kind:'question',mode:'url',id:'url1',taskId:'task_m5',summary:'Sign in',url:'https://example.com/login'},m=model([A,link]);rows(m.presentation).filter(r=>r.taskId==='task_m5').forEach(r=>Object.assign(r,{kind:'needs-you',line:'Sign in',need:needFor('question','url1','Sign in')}));m.status.questions.push({questionId:'url1',taskId:'task_m5',mode:'url',createdAt:new Date(now).toISOString()});
   await p.evaluate(m=>cuejackUpdate(m),m);const n=(await p.sent()).length;await p.locator(`button.pill[aria-label="Answer ${M5}"]`).click();assert.equal((await p.sent()).length,n,'a link is no form to open');assert.equal(await p.evaluate(()=>document.activeElement.dataset.k),'n:question:url1');}
  {// The form's labels and choices show as given: two that differ only in case stay two.
   const p=await page('dark');await p.set([q('case','Which proxy?',[T('http_proxy'),T('HTTP_PROXY',{required:true}),one('noProxy',['on','ON']),{...one('Set',['a','A']),kind:'several'}])]);const c=card(p,'Which proxy?');
   assert.deepEqual(await c.locator('.qlabel').allInnerTexts(),['http_proxy','HTTP_PROXY *','noProxy','Set']);assert.deepEqual(await c.locator('.qopt').allInnerTexts(),['on','ON','a','A']);
   await c.locator('textarea').first().fill('x');assert.equal(await c.locator('.qneed').innerText(),'Still needed: HTTP_PROXY');}
  {// Another device's same answer was first: this press sent nothing, and what the owner typed stays.
   const p=await page('dark');await p.set([TEXT()]);const c=card(p,'What went wrong');await c.locator('textarea').fill('The list was empty');await send(c).click();await p.set([TEXT({state:'sending'})]);await p.set([TEXT({state:'ended',controls:undefined,gone:true,outcomes:1,words:'Answered on iPhone.',answered:[{text:'The list was empty'},{label:'HTTP_PROXY',text:'one\ntwo'}]})]);assert.deepEqual(await c.locator('.qanswered').allInnerTexts(),['The list was empty','HTTP_PROXY: one\ntwo']);await p.shot('ended-answered');
   assert.equal(await c.locator('.qmine').innerText(),'The list was empty');assert.ok(await c.getByText('Answered on iPhone.').isVisible());assert.equal(await c.getByText('Sent',{exact:true}).count(),0);assert.ok(await c.getByRole('button',{name:/Copy/}).isVisible());}
  {// A name that every object has is text like any other.
   const p=await page('dark');await p.set([q('proto','Names?',[T('__proto__'),{...one('constructor',['a','b']),kind:'several'}]),APPROVAL]);const c=card(p,'Names?');await c.locator('textarea').fill('x');await c.getByText('b',{exact:true}).click();await send(c).click();assert.deepEqual((await p.last()).inputs,[{at:0,text:'x'},{at:1,picks:[1]}]);assert.ok(await p.getByText('npm install').isVisible());}
  {// A secret leaves the drafts and the document when the popover closes and at every end, on every tab; the rest stays.
   const p=await page('dark'),holds=()=>p.evaluate(()=>JSON.stringify([[...answers.values()].map(d=>[...d.inputs]),[...drafts],[...document.querySelectorAll('input')].map(x=>x.value)]).includes('hunter2')),fill=async c=>{await c.getByLabel('User').fill('build-bot');await c.getByLabel('Password').fill('hunter2');assert.equal(await holds(),true);};
   await p.set([SECRET()]);const c=card(p,'package registry');await fill(c);assert.ok(await c.getByText('Looks like a password or key.').isVisible());await p.shot('secret');
   await p.evaluate(()=>cuejackShown(false));assert.equal(await holds(),false,'a secret outlived the popover');await p.evaluate(()=>cuejackShown(true));assert.equal(await c.getByLabel('User').inputValue(),'build-bot');
   // A form that is read again does not hide which value is secret.
   await fill(c);await p.set([SECRET({controls:undefined,state:'loading',owner:false}),DB({owner:false})]);await p.evaluate(()=>cuejackShown(false));assert.equal(await holds(),false,'a secret outlived the popover while its form was read');await p.evaluate(()=>cuejackShown(true));
   for(const [end,how] of [[[SECRET({state:'sent'})],'sent'],[[SECRET({state:'ended',controls:undefined,gone:true,words:'The agent withdrew the question.'})],'ended'],[[],'gone']]){await p.set([SECRET()]);await fill(c);await p.evaluate(()=>{tab='settings';render();});await p.set(end);assert.equal(await holds(),false,'a secret stays when its question is '+how);
    assert.equal(await p.evaluate(()=>[...answers.values()].some(d=>[...d.inputs.values()].some(v=>v.text==='build-bot'))),how==='ended');await p.evaluate(()=>{tab='ws';render();});await p.clock.runFor(1100);await p.set([]);}}
  {// Several: one is open, a half-written one folds as a draft; an ended one keeps the owner's text, an unread one is no end.
   const p=await page('dark');await p.set([DB(),TEXT({taskId:'task_poc'}),PORT({taskId:'task_au2'})]);assert.equal(await p.locator('.qf').count(),1);const c=card(p,'What went wrong');await c.getByRole('button',{name:'Answer '+POC}).click();assert.equal(await p.evaluate(()=>document.activeElement.tagName),'TEXTAREA');await p.keyboard.type('The list was empty');
   await card(p,'Which database').getByRole('button',{name:'Answer '+M5}).click();assert.ok(await c.getByText('Draft').isVisible());await p.locator('#main').evaluate(m=>{m.scrollTop=0;});await p.shot('several');
   await p.set([DB(),TEXT({taskId:'task_poc',state:'unread',gone:true})]);assert.equal(await p.getByText('No longer waiting').count(),0);
   await p.set([DB(),TEXT({state:'ended',controls:undefined,gone:true,taskId:'task_poc',words:'Answered on iPhone.'}),PORT({state:'ended',controls:undefined,gone:true,words:'x'})]);assert.equal(await p.locator('.card.question:not([inert])').count(),2,'an ended question without the owner’s words leaves');assert.equal(await c.locator('.qmine').innerText(),'The list was empty');await p.shot('ended');
   await c.getByRole('button',{name:'Done'}).click();assert.deepEqual([(await p.last()).id,(await p.last()).value],['why',false]);
   // A question its caller decides: one action opens it, also from a task page, and a lost one can be repeated.
   const row=DB({owner:false});await p.set([],{rows:[row]});assert.equal(await p.locator('.card.question:not([inert])').count(),0);const go=p.getByRole('button',{name:'Answer '+M5,exact:true});await go.click();await go.click();assert.deepEqual((await p.sent()).slice(-2).map(m=>[m.action,m.value]),[['question-open',true],['question-open',true]]);
   await p.set([DB({owner:false,state:'loading',controls:undefined})]);assert.equal(await p.locator('.card.question .spinner').count(),1);await p.set([row]);assert.ok(await p.locator('.card.review.question').getByText('Caller decides').isVisible());assert.equal(await p.evaluate(()=>document.activeElement.at),0,'the opened card takes the focus');await p.locator('#main').evaluate(m=>{m.scrollTop=0;});await p.shot('caller');
   await p.getByRole('button',{name:'Close',exact:true}).click();assert.equal((await p.last()).value,false);}
  {// Each opening puts the focus in the first empty control; a refresh keeps it where it is, also between names that look alike.
   const p=await page('dark'),at=()=>p.evaluate(()=>document.activeElement.dataset.q);await p.set([q('f','Names?',[one('a',['x','y']),T('a:0'),T('b')])]);assert.equal(await at(),undefined);await p.locator('textarea').first().focus();await p.set([q('f','Names?',[one('a',['x','y']),T('a:0'),T('b')]),DB()]);assert.equal(await at(),'f/1');
   await p.locator('textarea').last().focus();await p.evaluate(()=>{cuejackShown(false);cuejackShown(true);});assert.equal(await at(),'f/0/0');}
  {// A form higher than the view keeps its buttons in view.
   const p=await page('dark',560);await p.set([RELEASE()]);const c=card(p,'details of the release'),b=await send(c).boundingBox(),m=await p.locator('#main').boundingBox();assert.ok(b.y>m.y&&b.y+b.height<=m.y+m.height,'Send is out of view');await p.shot('long');
   // The field in use, its ring and its refusal are clear of the buttons: Tab both ways, the choice, a growing box, a refusal.
   const clear=where=>p.evaluate(()=>{let x=document.activeElement,m=document.getElementById('main').getBoundingClientRect(),a=x.closest('.card').querySelector('.actions').getBoundingClientRect(),e=x.closest('.qfield').querySelector('.qerr'),r=(x.closest('.qopt')||x).getBoundingClientRect(),many=x.closest('.many')?.getBoundingClientRect();return x.closest('.long')&&r.top-4>=m.top&&Math.max(r.bottom+4,e?e.getBoundingClientRect().bottom:0,many?many.bottom:0)<=a.top-12+.5&&(!many||r.top>=many.top&&r.bottom<=many.bottom)?'':JSON.stringify([x.dataset.q,r.top,r.bottom,e?.getBoundingClientRect().bottom,m.top,a.top]);}).then(bad=>assert.equal(bad||'','',where));
   const form=[T('A'),REGIONS,...'bcdefgh'.split('').map(l=>T(l))],many=o=>q('reg','Which servers?',form,o);await p.set([many()]);const l=card(p,'Which servers');
   await l.getByRole('textbox',{name:'A',exact:true}).focus();for(let i=0;i<8;i++){await p.keyboard.press('Tab');await clear('Tab '+i);}await p.keyboard.type('x');await p.keyboard.press('Shift+Enter');await p.keyboard.press('Shift+Enter');await clear('a growing box');
   await p.set([many(),DB({taskId:'task_poc'})]);await clear('a refresh');for(let i=0;i<8;i++){await p.keyboard.press('Shift+Tab');await clear('Shift+Tab '+i);}
   await p.keyboard.press('Tab');for(let i=0;i<10;i++){await p.keyboard.press('ArrowDown');await clear('choice '+i);}
   let outcomes=0;for(const at of [1,2,8]){await send(l).click();await p.set([many({state:'sending'})]);await p.set([many({outcomes:++outcomes,refused:{at,message:'give another value'}})]);assert.equal(await p.evaluate(()=>document.activeElement.at),at);await clear('a refusal of '+at);}
   // "Not confirmed" comes into view above the buttons, and Return on Send repeats the answer, also after a refresh.
   await l.getByRole('textbox',{name:'A',exact:true}).focus();await p.keyboard.type('z');await p.keyboard.press('Enter');const lost=await p.last(),unsure=many({state:'unconfirmed',outcomes:++outcomes});await p.set([many({state:'sending'})]);await p.evaluate(()=>cuejackBusy(true));await p.set([unsure]);await p.evaluate(()=>cuejackBusy(false));
   const note=await l.locator('.qwarn').boundingBox(),bar=await l.locator('.actions').boundingBox();assert.ok(note.y+note.height<=bar.y-11.5&&note.y>m.y,'"Not confirmed" is out of view');
   await p.set([unsure,DB({taskId:'task_poc'})]);const before=(await p.sent()).length;await p.keyboard.press('Enter');assert.equal((await p.sent()).length,before+1,'Return on Send repeats');assert.deepEqual((await p.last()).inputs,lost.inputs);
   await p.locator('#main').evaluate(m=>{m.scrollTop=0;});await p.set([unsure]);assert.equal(await p.locator('#main').evaluate(m=>m.scrollTop),0,'a refresh scrolled back to the field');
   assert.ok(await l.evaluate(c=>{c.scrollIntoView({block:'end'});return c.getBoundingClientRect().bottom-c.querySelector('.actions').getBoundingClientRect().bottom>=1;}),'the buttons cover the card’s edge');
   await p.set([DB({state:'unread',controls:undefined})]);await p.getByRole('button',{name:'Retry'}).last().click();assert.equal(await p.evaluate(()=>JSON.parse(raw.at(-1)).action),'refresh');}
  // One question on its row, on its task's own page, and after its task's report: the owner's and its caller's.
  for(const scheme of ['dark','light'])for(const [name,made] of Object.entries(read('question-pages.json'))){const p=await page(scheme),owner=name.startsWith('owner'),{detail,...home}=made,update=m=>p.evaluate(m=>cuejackUpdate(m),m);Object.assign(home,{machines:[],questions:owner?[DB()]:[]});
   await update(home);const answer=p.locator('.trow').getByRole('button',{name:'Answer '+M5,exact:true}),gold=async b=>/\bneeds\b/.test(await b.getAttribute('class'));assert.equal(await answer.count(),1,name+': the row’s Answer');assert.equal(await gold(answer),owner);assert.equal(await p.locator('.card.question').count(),owner?1:0);
   await answer.scrollIntoViewIfNeeded();await p.shot('row-'+name);await update({...home,detail});const page_=p.locator('.task-page'),own=page_.getByRole('button',{name:'Answer',exact:true});assert.equal(await own.count(),1,name+': the page’s Answer');assert.equal(await gold(own),owner);assert.ok(!(await page_.innerText()).includes('phone'));await p.shot('page-'+name);
   await own.click();assert.deepEqual([(await p.last()).action,(await p.last()).id,(await p.last()).value],['question-open','db',true]);await update({...home,questions:[DB({owner})]});assert.ok(await card(p,'Which database').isVisible());assert.equal(await p.evaluate(()=>document.activeElement.at),0,name+': its card has the focus');}
  for(const scheme of ['dark','light']){const p=await page(scheme);await p.set([DB()]);await p.getByText('Postgres').click();await p.evaluate(()=>document.activeElement.blur());await p.shot('card');await p.set([REGION()]);await p.shot('many');
   if(scheme==='light'){await p.set([DB(),TEXT({taskId:'task_poc'})]);await p.shot('several');await p.set([RELEASE()]);await p.shot('long');await p.set([SECRET()]);await p.shot('secret');}}
  console.log('PASS: question card');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
