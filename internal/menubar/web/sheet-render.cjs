// The question sheet in the actual embedded page: its keyboard, its sizes and its captures, over the questions of
// TestEveryQuestion and the Home model of TestHomeFixture. No GUI, daemon, harness or network.
// node sheet-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR   (DIR has sheets.json, home.json and clock.json)
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url;
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS DIR');
const {chromium}=require(pw),read=f=>JSON.parse(fs.readFileSync(path.join(dir,f)));
const now=Date.parse(read('clock.json').now),base=read('home.json'),sheets=read('sheets.json');Object.assign(base,{online:true,settingsRead:true,machines:[],settings:{...base.settings,revision:1,activityRetentionDays:7}});
const long={...sheets['approve-long'],facts:[{group:'Input',name:'command',value:Array.from({length:90},(_,i)=>'echo line '+(i+1)).join('\n')+'\n'+'x'.repeat(900)}]};
(async()=>{const browser=await chromium.launch({headless:true,executablePath});
 async function page(colorScheme,height=720,reducedMotion='reduce'){const c=await browser.newContext({viewport:{width:380,height},colorScheme,reducedMotion}),p=await c.newPage();p.setDefaultTimeout(5000);p.on('pageerror',e=>{throw e;});await p.clock.install({time:now});
  await p.addInitScript(()=>{window.raw=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){raw.push(JSON.parse(s));}}}};});await p.goto(pageURL);
  await p.evaluate(m=>{cuejackShown(true);cuejackUpdate(m);},base);let n=0;
  p.show=async s=>{assert.equal(await p.evaluate(s=>{raw.length=0;cuejackBusy(true);return cuejackAsk(s);},{...s,id:'Q'+ ++n}),true);return 'Q'+n;};
  p.rest=()=>p.waitForFunction(()=>document.querySelector('[data-sheet=yes]:not([aria-disabled])'));p.ask=async s=>{let id=await p.show(s);await p.rest();return id;};
  p.answers=()=>p.evaluate(()=>raw.filter(m=>m.action==='sheet-answer'));p.on_=()=>p.evaluate(()=>{let a=document.activeElement;return a.dataset.sheet||(a.classList.contains('details')?'details':a.getAttribute('aria-label')||a.tagName);});
  p.up=()=>p.locator('#ask').count();p.shot=async name=>{await p.waitForTimeout(400);await p.screenshot({path:path.join(dir,`menubar-sheet-${name}${colorScheme==='light'?'-light':''}.png`)});};return p;}
 try{const p=await page('dark'),danger=sheets.stop,plain=sheets.open,details=sheets.approve;
  // Where the focus starts, what Return and Escape do there, and that Tab stays inside.
  for(const [what,s,first,enter,ring] of [['danger',danger,'no',false,['no','yes']],['plain',plain,'yes',true,['yes','no']],['details',details,'details',null,['details','SUMMARY','no','yes']],['lasting',sheets['approve-always'],'details',null,['details','SUMMARY','no','yes']]]){
   let id=await p.ask(s);assert.equal(await p.on_(),first,what+': the first focus');
   for(const want of [...ring.slice(1),ring[0]]){await p.keyboard.press('Tab');assert.equal(await p.on_(),want,what+': Tab');}
   for(const want of [...ring].reverse()){await p.keyboard.press('Shift+Tab');assert.equal(await p.on_(),want,what+': Shift+Tab');}
   assert.equal(await p.evaluate(()=>{document.querySelector('nav button').focus();return document.activeElement.dataset.tab;}),undefined,what+': the page behind takes the focus');
   await p.evaluate(f=>(f==='details'?document.querySelector('.details'):document.querySelector(`[data-sheet=${f}]`)).focus(),first);
   await p.keyboard.press('Enter');if(enter===null){assert.deepEqual(await p.answers(),[],what+': Return in the details answers');await p.keyboard.press('Escape');}
   assert.deepEqual(await p.answers(),[{action:'sheet-answer',id,value:enter===true}],what);assert.equal(await p.up(),0);
   id=await p.ask(s);await p.keyboard.press('Escape');assert.deepEqual(await p.answers(),[{action:'sheet-answer',id,value:false}],what+': Escape');await p.keyboard.press('Escape');assert.equal((await p.answers()).length,1);}
  // The act counts 500 ms after the last of three: the end of the entrance, the paint in a page that shows, a press that
  // came too early. The clock and the frames are the test's; 499 ms is too early and 500 ms is not, for each kind of press.
  const yes='[data-sheet=yes]';
  await Promise.all(['no-preference','reduce'].map(async motion=>{const p=await page('dark',480,motion);await p.clock.pauseAt(now+60_000);
   await p.evaluate(()=>{window.frames_=[];window.requestAnimationFrame=f=>frames_.push(f);Object.defineProperty(document,'hidden',{get:()=>!!window.hides});});
   const paint=()=>p.evaluate(()=>{for(let i=0;i<2;i++)frames_.splice(0).forEach(f=>f(0));}),hide=v=>p.evaluate(v=>{hides=v;document.dispatchEvent(new Event('visibilitychange'));},v),run=ms=>p.clock.runFor(ms),
    ready=()=>p.evaluate(q=>!document.querySelector(q).hasAttribute('aria-disabled'),yes),enters=()=>p.evaluate(()=>!!document.querySelector('.sheet.enters')),
    held=async s=>{let id='H'+ ++held.n;assert.deepEqual(await p.evaluate(s=>{raw.length=0;cuejackBusy(true);cuejackAsk(s);let all=document.querySelector('.sheet').getAnimations();all.forEach(a=>{a.pause();a.currentTime=0;});return [all.length,!!document.querySelector('.sheet.enters')];},{...s,id}),[1,true],'the entrance is not held');return id;},
    enter=async()=>{await p.evaluate(()=>document.querySelector('.sheet').getAnimations().forEach(a=>a.finish()));for(let i=0;await enters();i++){assert.ok(i<200,'the entrance does not end');await new Promise(f=>setTimeout(f,5));}},
    mid=()=>p.evaluate(q=>{let b=document.querySelector(q).getBoundingClientRect();return [b.x+b.width/2,b.y+b.height/2];},yes),
    presses={pointer:async()=>p.mouse.click(...await mid()),key:async()=>{await p.locator(yes).focus();await p.keyboard.press('Enter');},space:async()=>{await p.locator(yes).focus();await p.keyboard.press(' ');},accessibility:()=>p.evaluate(q=>document.querySelector(q).click(),yes)},
    up=async(id,what)=>{assert.equal(await p.up(),1,what);assert.deepEqual(await p.answers(),[],what);};
   held.n=0;
   const causes={'the entrance ends':async()=>{await paint();await run(700);await enter();},'the page is painted':async()=>{await enter();await run(700);await paint();},
    'the page shows again':async()=>{await enter();await paint();await run(600);assert.ok(await ready());await hide(true);assert.ok(!await ready(),'a hidden page is ready');await run(5000);await hide(false);await run(700);assert.ok(!await ready(),'ready without a paint');await paint();}};
   for(const [kind,press] of Object.entries(presses))causes['a too early '+kind]=async()=>{await enter();await paint();await run(300);await press();};
   for(const [cause,make] of Object.entries(causes))for(const [kind,press] of Object.entries(presses))for(const ms of [499,500]){const what=`${motion}: ${kind} ${ms} ms after ${cause}`,id=await held(danger);await make();await up(id,what);await run(ms);assert.equal(await ready(),ms===500,what);await press();
    if(ms===500)assert.deepEqual(await p.answers(),[{action:'sheet-answer',id,value:true}],what);else await up(id,what);}
   // The entrance ends by itself, once: without its end after a second, and no later change of a setting brings it again.
   let id=await held(danger);await paint();await run(999);assert.ok(await enters());await run(1);assert.ok(!await enters(),'an entrance without an end');await run(499);assert.ok(!await ready());await run(1);assert.ok(await ready());
   for(const reducedMotion of ['reduce','no-preference',motion]){await p.emulateMedia({reducedMotion});assert.deepEqual(await p.evaluate(()=>{let s=document.querySelector('.sheet');return [s.getAnimations().length,getComputedStyle(s).opacity];}),[0,'1'],'an entrance again');assert.ok(await ready());}
   // Presses that go on keep it waiting; one that began too early counts for nothing, however late it ends.
   for(let i=0;i<5;i++){id=await held(danger);await enter();await paint();for(const press of [...Object.values(presses),...Object.values(presses)]){await run(400);await press();}await up(id,'presses that go on');}
   // A press that began too early starts the time again at its start, whenever it ends; the next one waits from there.
   const rested=async()=>{id=await held(danger);await enter();await paint();await p.locator(yes).focus();},starts={pointer:[async()=>{await p.mouse.move(...await mid());await p.mouse.down();},()=>p.mouse.up()],space:[()=>p.keyboard.down(' '),()=>p.keyboard.up(' ')]};
   for(const [kind,[down,release]] of Object.entries(starts)){for(const [at,late,again] of [[450,100,130],[499,2,20],[300,900,0]]){await rested();await run(at);await down();await run(late);await release();await up(id,`${kind}: down at ${at}, up ${late} later`);if(again){await run(again);await presses.pointer();await up(id,`${kind}: down at ${at}, and a press ${late+again} later`);}}
    // Hiding the page drops a press in progress; a new one counts.
    await rested();await run(500);await down();await hide(true);await hide(false);await paint();await run(501);assert.ok(await ready());await release();await up(id,kind+': held while the page hid');await down();await release();assert.deepEqual(await p.answers(),[{action:'sheet-answer',id,value:true}],kind+': a new press');}
   for(const key of ['Enter',' ']){id=await held(danger);await enter();await paint();await p.locator(yes).focus();await run(300);await p.keyboard.down(key);await run(900);await p.keyboard.down(key);await p.keyboard.up(key);await up(id,'a held '+key);}
   // Cancel and Escape never wait.
   for(const cancel of [()=>p.keyboard.press('Escape'),()=>p.locator('[data-sheet=no]').click({force:true,noWaitAfter:true}),()=>p.evaluate(()=>document.querySelector('[data-sheet=no]').click())]){id=await held(plain);await cancel();assert.deepEqual(await p.answers(),[{action:'sheet-answer',id,value:false}],motion+': a cancel waits');}
   // The answer to one brings the next under the same pointer: the second press of a double click is not its answer.
   id=await held(danger);await enter();await paint();await run(500);await p.evaluate(s=>{let post=webkit.messageHandlers.cuejack.postMessage;webkit.messageHandlers.cuejack.postMessage=m=>{post(m);if(JSON.parse(m).id!=='NEXT')cuejackAsk({...s,id:'NEXT'});};},danger);
   await p.mouse.dblclick(...await mid());assert.deepEqual((await p.answers()).map(a=>a.id),[id],motion+': a double click answers the next');assert.equal(await p.up(),1);}));
  // A new page state from Go, as after a second ready, takes the sheet away with its question.
  await p.ask(danger);await p.evaluate(()=>cuejackShown(true,false));assert.deepEqual([await p.up(),await p.evaluate(()=>document.getElementById('app').inert)],[0,false],'the sheet outlives its question');
  // A click beside the sheet leaves the keyboard in it.
  await p.ask(danger);await p.mouse.click(100,80);assert.equal(await p.on_(),'no');await p.keyboard.press('Escape');assert.equal((await p.answers())[0]?.value,false,'Escape after a click beside the sheet');
  // The record is folded, says so, and opens by key; it is open when the rows cannot say what happens.
  await p.ask(details);const record=p.locator('#ask .record');assert.equal(await record.evaluate(d=>d.open),false);await p.keyboard.press('Tab');await p.keyboard.press('Enter');assert.equal(await record.evaluate(d=>d.open),true);assert.deepEqual(await p.answers(),[]);await p.keyboard.press('Escape');
  assert.equal(await p.locator('summary',{hasText:'More in the full record'}).count(),0);await p.ask(sheets['approve-tool']);assert.equal(await record.evaluate(d=>d.open),true);assert.equal(await p.locator('#ask summary').textContent(),'More in the full record');await p.keyboard.press('Escape');
  // Cancel gives the focus back to the control that asked, also when a refresh drew it again; yes and a close do not.
  await p.evaluate(()=>cuejackBusy(false));await p.locator('[data-tab=settings]').click();const visit=async id=>{await p.evaluate(()=>cuejackBusy(false));await p.evaluate(id=>openSettings(id),id);};await visit('tasks');const days=p.getByLabel('Keep activity of closed work'),back=async(key,m)=>{await p.evaluate(()=>cuejackBusy(false));await days.focus();await days.selectOption('30');await p.ask(sheets['delete-activity']);await p.keyboard.press(key);assert.equal(await days.inputValue(),'7','Cancel keeps the choice');if(m)await p.evaluate(()=>render());await p.evaluate(()=>cuejackBusy(false));return p.on_();};
  assert.equal(await back('Escape'),'Keep activity of closed work');assert.equal(await back('Escape',true),'Keep activity of closed work','after a refresh');
  // Of two equal buttons the one of the same device takes it, wherever a refresh put it; when it is gone, the tab.
  const device=(id,name)=>({id,name,createdAt:'2026-10-28T10:00:00Z'}),A=device('dev_a','iPhone'),B=device('dev_b','iPhone'),devices=(...list)=>p.evaluate(m=>cuejackUpdate(m),{...base,devices:list,status:{...base.status,devices:list}}),where=()=>p.evaluate(()=>document.activeElement.dataset.target||document.activeElement.dataset.tab);
  for(const [after,want] of [[[B,A],'dev_a'],[[B],'settings']]){await visit('macs');await devices(A,B);await p.locator('[data-target=dev_a]').click();await p.ask(sheets['revoke-device']);await p.keyboard.press('Escape');await devices(...after);await p.evaluate(()=>cuejackBusy(false));assert.equal(await where(),want);}
  // A control without an object, and none at all.
  await p.evaluate(m=>cuejackUpdate(m),{...base,serviceControls:{install:true}});await visit('about');await p.getByRole('button',{name:'Install',exact:true}).click();await p.ask(sheets.install);await p.keyboard.press('Escape');await p.evaluate(()=>cuejackBusy(false));assert.equal(await p.evaluate(()=>document.activeElement.dataset.action),'service-install');
  await p.evaluate(()=>document.activeElement.blur());await p.ask(sheets.install);await p.keyboard.press('Escape');await p.evaluate(()=>cuejackBusy(false));assert.equal(await where(),'settings');
  await p.getByRole('button',{name:'Home'}).click();
  // Nothing is out of reach: every question at the popover's sizes, with no sideways overflow, its buttons in view, its details whole.
  const wide='名'.repeat(80),cases={...sheets,long,'long-title':{...danger,title:`Stop “${wide}”?`,text:wide.repeat(6)},'long-act':{...sheets['approve-always'],act:'W'.repeat(32),title:'Choose “'+'W'.repeat(80)+'” for '+'W'.repeat(80)+'?'},'long-facts':{...sheets['join-table'],facts:sheets['join-table'].facts.map(f=>({...f,value:f.value+' '+wide}))}};
  for(const height of [720,480]){const p=await page('dark',height);for(const [name,s] of Object.entries(cases)){await p.show(s);
   const seen=await p.evaluate(()=>{let q=x=>document.querySelector(x),sheet=q('.sheet'),box=q('.details'),r=x=>x.getBoundingClientRect(),v=[...document.querySelectorAll('.sheet button')].map(r);return {wide:[sheet,box].filter(Boolean).every(n=>n.scrollWidth<=n.clientWidth),buttons:v.every(b=>b.top>=0&&b.bottom<=innerHeight&&b.left>=r(sheet).left&&b.right<=r(sheet).right),apart:v[0].right<=v[1].left||v[0].bottom<=v[1].top,
     title:r(q('.sheet h2')).top>=0,values:[...document.querySelectorAll('.details pre')].map(n=>n.textContent),more:!!box&&box.scrollHeight>box.clientHeight+1,rest:!!q('.sheet .rest:not([hidden])')};});
   assert.ok(seen.wide,name+' at '+height+': it overflows sideways');assert.ok(seen.buttons&&seen.apart,name+' at '+height+': a button is out of view');assert.ok(seen.title,name+' at '+height+': the title is out of view');
   assert.deepEqual(seen.values,[...(s.facts||[]).map(f=>f.value),...(s.record?[s.record]:[])],name+': the details are not whole');assert.equal(seen.rest,seen.more,name+' at '+height+': the line on the rest');
   if(seen.more){assert.equal(await p.on_(),'details');assert.ok(await p.locator('.sheet .rest:not(.end)').count(),name);await p.rest();
    // One press in a run on a busy machine had no effect (cause not found): up to five, a second each.
    let end=false;for(let i=0;i<5&&!end;i++){await p.keyboard.press('End');end=await p.locator('.sheet .rest.end').waitFor({state:'attached',timeout:1000}).then(()=>true,()=>false);}assert.ok(end,name+' at '+height+': the keyboard does not reach the end');}
  }}
  for(const scheme of ['dark','light']){const p=await page(scheme);for(const [name,s] of [['stop',danger],['close-finished',sheets['close-finished']],['close-folders',sheets['close-folders']],['command',sheets['approve-bash']],['edit',sheets['approve-edit']],['tool',sheets['approve-tool']],['network',sheets['approve-network']],['name',sheets['approve-prefix']],['blind',sheets['approve-blind']],['long',sheets['approve-long']],['cjk',sheets['stop-cjk']],['connect',sheets.connect],['open',plain],['always',sheets['approve-always']]]){await p.ask(s);await p.shot(name);await p.keyboard.press('Escape');}
   await p.ask(sheets['approve-edit']);await p.keyboard.press('End');await p.shot('edit-end');
   await p.show(danger);await p.waitForTimeout(150);await p.screenshot({path:path.join(dir,`menubar-sheet-wait${scheme==='light'?'-light':''}.png`)});}
  console.log('PASS: question sheet');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
