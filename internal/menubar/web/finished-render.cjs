// Visual proof of an orchestrator's finished workspaces on Home: the embedded page with the models TestFinishedLine writes.
// No GUI, daemon, harness or network.
// CUEJACK_HOME_FIXTURE=DIR make test PKGS=./internal/menubar RUN='TestFinishedLine|TestHomeFixture' GATE_FRESH=1
// node finished-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url;
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS DIR');
const scenes=JSON.parse(fs.readFileSync(path.join(dir,'finished.json')));
(async()=>{
 const browser=await require(pw).chromium.launch({headless:true,executablePath});
 try{for(const colorScheme of ['dark','light']){
  const c=await browser.newContext({viewport:{width:380,height:900},colorScheme,reducedMotion:'reduce'}),p=await c.newPage();p.on('pageerror',e=>{throw e;});
  // The ages are from the fixtures' clock (TestHomeFixture).
  await p.clock.setFixedTime(new Date(JSON.parse(fs.readFileSync(path.join(dir,'clock.json'))).now));
  await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});
  await p.goto(pageURL);
  const show=m=>p.evaluate(m=>window.cuejackUpdate(m),m),names=()=>p.locator('.bcard .bname').allTextContents(),copy=m=>JSON.parse(JSON.stringify(m)),
   last=()=>p.evaluate(()=>window.calls.at(-1)),cardsOf=m=>m.presentation.repositories.flatMap(r=>r.workspaces).filter(w=>w.card);
  for(const [name,m] of Object.entries(scenes).filter(([n])=>n!=='far')){
   await show(m);
   const cut=await p.evaluate(()=>({wide:document.documentElement.scrollWidth>innerWidth,out:[...document.querySelectorAll('.fin *')].filter(n=>n.getBoundingClientRect().right>innerWidth-8).map(n=>n.className+n.textContent)}));
   assert.deepEqual(cut,{wide:false,out:[]},name+' at 380 px');
   const at=await p.locator('.fin').count();
   assert.equal(at,1,name+': one line');
   await p.locator('.fin').evaluate(n=>n.scrollIntoView({block:'center'}));
   await p.screenshot({path:path.join(dir,`menubar-finished-${name}-${colorScheme}.png`)});
  }
  const head=p.locator('.fin>.stopped-toggle'),rows=p.locator('.fin-row');
  // Closed: the count of the status, under its session's row; no finished card, every other card stays.
  await show(scenes.closed);
  assert.match(await head.innerText(),/^13\s+finished$/);assert.equal(await rows.count(),0);
  assert.ok(await p.evaluate(()=>document.querySelector('.fin').previousElementSibling.textContent.includes('cuejack-orchestrator')),'under its session');
  const running=cardsOf(scenes.closed).filter(w=>!w.card.finished).map(w=>w.card.title);assert.ok(running.length>2);
  assert.deepEqual((await names()).filter(n=>running.includes(n)).sort(),[...running].sort());
  assert.equal(await p.locator('.bcard',{hasText:'open-store'}).count(),0);
  await head.click();
  assert.deepEqual(await last(),{action:'finished',id:'claude-cli-000474',path:'/Users/owner/cuejack/.git',value:true});
  await p.evaluate(()=>window.cuejackBusy(false));
  // The focus comes back to the line after a read, and when a focused card folds.
  await show(scenes.closed);await head.focus();await p.keyboard.press('Enter');await p.evaluate(()=>window.cuejackBusy(true));await show(scenes.reading);await show(scenes.open);await p.evaluate(()=>window.cuejackBusy(false));
  const inFocus=()=>p.evaluate(()=>document.activeElement.className+' '+document.activeElement.getAttribute('aria-expanded'));
  assert.equal(await inFocus(),'stopped-toggle true');
  {const m=copy(scenes.closed),w=cardsOf(m).find(w=>w.card.title==='open-store');delete w.card.finished;w.state='kept';await show(m);await p.locator('.bcard',{hasText:'open-store'}).locator('button').focus();await show(scenes.closed);assert.equal(await inFocus(),'stopped-toggle false');await p.evaluate(()=>document.activeElement.blur());}
  // While it reads: the names and a spinner, no button.
  await show(scenes.reading);assert.equal(await rows.count(),13);assert.equal(await p.locator('.fin .spinner').count(),1);assert.equal(await p.locator('.fin button').count(),1);
  // Every reason is a word of Go's, and one button closes.
  await show(scenes.open);assert.equal(await rows.count(),13);
  assert.deepEqual(await p.locator('.fin-why').allTextContents(),scenes.open.finished.rows.map(r=>r.why));
  await p.getByRole('button',{name:'Close 4…',exact:true}).click();assert.deepEqual(await last(),{action:'finished-close'});
  await p.evaluate(()=>window.cuejackBusy(false));
  // A second session's line without a row says whose it is; one that is not open shows no rows.
  {const m=copy(scenes.open);for(const w of cardsOf(m))if(w.card.title==='cart-rows')w.card.finished='other';await show(m);assert.equal(await p.locator('.fin').count(),2);assert.equal(await p.locator('.fin>[aria-expanded=true]').count(),1);}
  // The holders without a row (service.FinishedUnlisted) have one line without a name, before the cards, that opens as any other.
  {const m=copy(scenes.closed);for(const w of cardsOf(m))if(w.card.title==='cart-rows'||w.card.title==='stock-record')w.card.finished='unlisted';await show(m);const own=p.locator('.fin').nth(1);
   assert.equal(await p.locator('.fin').count(),2);assert.match(await own.innerText(),/^2\s+finished by others$/);assert.ok(await own.evaluate(n=>n.nextElementSibling.classList.contains('bcard')),'before the cards');
   await p.screenshot({path:path.join(dir,`menubar-finished-unlisted-${colorScheme}.png`)});
   await own.locator('button').click();assert.deepEqual(await last(),{action:'finished',id:'unlisted',path:'/Users/owner/cuejack/.git',value:true});await p.evaluate(()=>window.cuejackBusy(false));}
  await show(scenes.closing);assert.equal(await p.locator('.fin-step').innerText(),'Closing 4 of 4');assert.equal(await p.locator('.fin .spinner').count(),1);
  await show(scenes.failed);await p.locator('.fin').getByRole('button',{name:'Retry',exact:true}).click();assert.equal((await last()).value,true);
  await p.evaluate(()=>window.cuejackBusy(false));
  // The result stays, also when none is left.
  await show(scenes.partial);assert.equal(await p.locator('.fin-said').innerText(),scenes.partial.finished.result);
  {const m=copy(scenes.partial);for(const w of cardsOf(m))delete w.card.finished;m.finished.rows=[];m.finished.result='4 closed';await show(m);assert.equal(await p.locator('.fin-said').innerText(),'4 closed');
   await head.click();assert.equal((await last()).value,false);await p.evaluate(()=>window.cuejackBusy(false));delete m.finished;await show(m);assert.equal(await p.locator('.fin').count(),0);}
  // Also when its project left Home, and when Home is empty.
  for(const all of [false,true]){const m=copy(scenes.partial);m.finished.rows=[];m.finished.result='4 closed';m.presentation.repositories=m.presentation.repositories.filter(r=>!all&&r.path!==m.finished.path);await show(m);
   assert.equal(await p.locator('.fin-said').innerText(),'4 closed');if(!all)await p.screenshot({path:path.join(dir,`menubar-finished-gone-${colorScheme}.png`)});await head.click();assert.equal((await last()).value,false);await p.evaluate(()=>window.cuejackBusy(false));}
  // A card that finishes under the pointer stays until the pointer leaves it, over later updates too.
  {const m=copy(scenes.closed);for(const w of cardsOf(m))if(w.card.title==='open-store')delete w.card.finished;await show(m);
   const card=p.locator('.bcard',{hasText:'open-store'});await card.hover();await show(scenes.closed);assert.equal(await card.count(),1,'gone under the pointer');assert.match(await head.innerText(),/^12\s/);
   const later=copy(scenes.closed);later.presentation.agentCount++;await show(later);assert.equal(await card.count(),1,'gone at a later update');
   await p.mouse.move(2,2);assert.equal(await card.count(),0,'stays after the pointer left');assert.match(await head.innerText(),/^13\s/);}
  // A paired Mac's fold too; the line opens here only, to the names and ages, and says where to close them.
  await p.mouse.move(2,2);await show(scenes.far);const count=await p.evaluate(()=>window.calls.length),shot=n=>p.waitForTimeout(400).then(()=>p.screenshot({path:path.join(dir,`menubar-finished-far${n}-${colorScheme}.png`)}));
  assert.equal(await p.locator('.fin').count(),1);assert.match(await head.innerText(),/^17\s+finished$/);assert.equal(await p.locator('.bcard',{hasText:'open-store'}).count(),0);assert.ok(await p.evaluate(()=>document.querySelector('.fin').previousElementSibling.textContent.includes('cuejack-orchestrator')));await shot('');
  await head.click();assert.equal(await rows.count(),17);assert.equal(await p.locator('.fin button').count(),1,'read only');assert.equal(await p.locator('.fin-why').count(),0);assert.equal(await p.locator('.fin-said').innerText(),'Close them on Mac mini');
  assert.ok((await p.locator('.fin-age').allTextContents()).every(t=>/^\d+[hd]$/.test(t)));assert.equal(await p.evaluate(()=>window.calls.length),count,'nothing is asked');
  await p.locator('.fin').evaluate(n=>n.scrollIntoView({block:'center'}));await shot('-open');
  await show({...copy(scenes.far),agents:9});assert.equal(await rows.count(),17,'open over an update');await head.click();assert.equal(await rows.count(),0);
  // With only the paired Mac in the filter, this Mac's open line, whose Close acts here, is not there.
  await show({...copy(scenes.far),finished:scenes.open.finished});assert.equal(await p.locator('.fin').count(),2);
  await p.evaluate(()=>{chosen=new Set([shownRemotes()[0].machineId]);render();});assert.equal(await p.locator('.fin').count(),1);assert.equal(await p.getByRole('button',{name:/^Close/}).count(),0);
  await c.close();
 }}finally{await browser.close();}
 console.log('finished-render: OK');
})().catch(e=>{console.error(e);process.exitCode=1;});
