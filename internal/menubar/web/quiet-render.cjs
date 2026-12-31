// Visual proof of the quiet Lobby: the embedded page with the models TestQuietLobby writes, also after a hide.
// No GUI, daemon, harness or network.
// CUEJACK_HOME_FIXTURE=DIR make test PKGS=./internal/menubar RUN=TestQuietLobby GATE_FRESH=1
// node quiet-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url;
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS DIR');
const {now,model,scenes}=JSON.parse(fs.readFileSync(path.join(dir,'quiet.json')));
const LOBBY='1 stopped · 6 not heard from in a day',DAY=['s_regor','s_tabit','s_nash','s_dzib'];
(async()=>{
 const browser=await require(pw).chromium.launch({headless:true,executablePath});
 try{for(const colorScheme of ['dark','light']){
  const c=await browser.newContext({viewport:{width:380,height:900},colorScheme,reducedMotion:'reduce'}),p=await c.newPage();p.on('pageerror',e=>{throw e;});
  // The clock runs until pauseAt, which goes only forward.
  await p.clock.install({time:new Date(Date.parse(now)-3600000)});await p.clock.pauseAt(new Date(now));
  await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});
  await p.goto(pageURL);
  const copy=m=>JSON.parse(JSON.stringify(m)),show=m=>p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackBusy(false);},m),
   names=s=>p.locator(s+' .agent-name').allTextContents(),sent=()=>p.evaluate(()=>window.calls.filter(c=>/hide/.test(c.action))),clear=()=>p.evaluate(()=>{window.calls=[];}),
   row=n=>p.locator('.agent').filter({hasText:n}),btn=(n,exact=true)=>p.getByRole('button',{name:n,exact}),said=()=>p.locator('.undo-line').innerText().then(s=>s.replace(/\s+/g,' ')),
   shot=async name=>{await new Promise(r=>setTimeout(r,400));
    // main is the scroll container: nothing in it is wider than it, and no control is outside the popover.
    assert.deepEqual(await p.evaluate(()=>{const m=document.getElementById('main');return [m.scrollWidth>m.clientWidth,[...m.querySelectorAll('button')].filter(b=>b.getBoundingClientRect().right>innerWidth-8).map(b=>b.textContent)];}),[false,[]],name+' at 380 px');
    await p.screenshot({path:path.join(dir,`menubar-lobby-${name}-${colorScheme}.png`)});},
   focused=()=>p.evaluate(()=>document.activeElement.textContent);
  await p.evaluate(()=>window.cuejackShown(true));await show(model);
  // Folded: one line. A silent row has no sign and no button; one with work or a message has the sign and says it.
  assert.deepEqual(await names('.other'),['Reading notes','Trip plan','Atlas','Photo import','Release notes']);
  const line=p.locator('.other .stopped-toggle');assert.equal(await line.innerText(),LOBBY);assert.equal(await line.getAttribute('aria-expanded'),'false');
  for(const [n,sign,words] of [['Atlas',0,'not heard from for 3h'],['Release notes',1,'2 open tasks · not heard from for 1d'],['Photo import',1,'1 message waits · not heard from for 5h']]){
   assert.equal(await row(n).getByRole('img',{name:'Observation unavailable'}).count(),sign,n);assert.equal(await row(n).locator('button').count(),1,n+' has only itself to open');
   assert.ok((await row(n).locator('.activity').innerText()).includes(words),n);}
  assert.equal(await p.getByText(/Forget/).count(),0);
  await shot('folded');
  // Open: the two parts apart, a × only on this Mac's rows, and Hide N counts only them.
  await line.click();
  assert.deepEqual((await names('.other')).slice(5),['Sadr','Regor','Tabit','Nashira','Menkar','Dziban','Mizar']);
  assert.deepEqual(await p.locator('.other .fold-head .grow').allTextContents(),['Not heard from','Stopped']);
  assert.equal(await p.locator('.hide-one').count(),5);assert.equal(await row('Sadr').locator('button').count(),0,'a paired Mac is read only');
  // The name is the stronger one of a dimmed row, also beside the word stopped.
  const strong=await p.evaluate(()=>{const L=c=>{const v=c.match(/[\d.]+/g).slice(0,3).map(x=>{x/=255;return x<=.04045?x/12.92:((x+.055)/1.055)**2.4;});return .2126*v[0]+.7152*v[1]+.0722*v[2];},bg=L(getComputedStyle(document.body).backgroundColor),far=n=>{const l=L(getComputedStyle(n).color);return (Math.max(l,bg)+.05)/(Math.min(l,bg)+.05);};
   return [...document.querySelectorAll('.stopped-group .agent')].map(r=>[far(r.querySelector('.agent-name')),far(r.querySelector('.activity,.state')),+getComputedStyle(r.querySelector('.agent-name')).fontWeight,+getComputedStyle(r.querySelector('.activity,.state')).fontWeight]);});
  assert.equal(strong.length,7);for(const [a,b,w,v] of strong)assert.ok(a>b&&w>v&&b>=4.5,'the name is not stronger: '+[a,b,w,v]);
  await row('Regor').hover();await shot('open');await p.mouse.move(2,2);
  // Hide N asks nothing. No row goes before the model leaves it out; then the line has Undo, which gets the focus.
  const undone=ids=>({action:'unhide',ids}),busy=v=>p.evaluate(v=>window.cuejackBusy(v),v);
  await btn('Hide 4').click();
  assert.deepEqual(await sent(),[{action:'hide',ids:DAY}]);assert.equal(await p.locator('[role=alertdialog]').count(),0);assert.equal(await p.locator('.undo-line').count(),0);assert.equal(await line.innerText(),LOBBY);
  await busy(true);await p.evaluate(m=>window.cuejackUpdate(m),scenes.hidden);assert.equal(await btn('Undo').isEnabled(),false);await p.keyboard.press('Meta+z');assert.equal((await sent()).length,1,'an action runs');await busy(false);
  assert.equal(await said(),'4 hidden ⌘Z Undo');assert.equal(await line.innerText(),'1 stopped · 2 not heard from in a day');assert.equal(await focused(),'Undo');
  await show({...copy(scenes.hidden),lastRead:'x',generation:1});assert.equal(await focused(),'Undo','the next read keeps the focus');await shot('hidden');
  // What the model shows is never filtered: a row that work came for stands there, and the line counts the rest.
  await show(scenes.back);assert.match(await said(),/^3 hidden/);assert.equal(await row('Tabit').getByRole('img',{name:'Observation unavailable'}).count(),1);assert.ok((await row('Tabit').locator('.activity').innerText()).startsWith('1 open task'));await shot('came-back');
  // Undo sends the same handles once and ends the offer.
  await clear();await btn('Undo').click();await p.keyboard.press('Meta+z');assert.deepEqual(await sent(),[undone(DAY)]);assert.equal(await p.locator('.undo-line').count(),0);await show(model);assert.equal(await line.innerText(),LOBBY);
  // One hides alone, by its ×; ⌘Z is its Undo. After 6 s, a close or a failure there is no offer.
  const one=async()=>{await show(model);await clear();await btn('Hide Tabit').focus();await p.keyboard.press('Enter');assert.deepEqual(await sent(),[{action:'hide',ids:['s_tabit']}]);await show(scenes.one);assert.match(await said(),/^Tabit hidden/);await clear();},
   none=async why=>{assert.equal(await p.locator('.undo-line').count(),0,why);await p.keyboard.press('Meta+z');assert.deepEqual(await sent(),[],why);};
  await one();await shot('hidden-one');await p.keyboard.press('Meta+z');assert.deepEqual(await sent(),[undone(['s_tabit'])]);
  await one();await p.clock.runFor(5900);assert.equal(await btn('Undo').count(),1);await p.clock.runFor(200);await none('6 s');
  await one();await p.evaluate(()=>{window.cuejackShown(false);window.cuejackShown(true);});await none('closed');
  await show(model);await btn('Hide Tabit').focus();await p.keyboard.press('Enter');await clear();await p.evaluate(()=>window.cuejackError('Cuejack did not answer'));await show(scenes.one);await none('failed');await p.evaluate(()=>window.cuejackError(''));
  // A second hide takes the first one's line out at once, and its failure, with the model unchanged, brings none back.
  await one();await btn('Hide Regor').focus();await p.keyboard.press('Enter');assert.equal(await p.locator('.undo-line').count(),0,'replaced');assert.equal(await btn('Hide 3').count(),1);
  await clear();await busy(true);await busy(false);await p.evaluate(()=>window.cuejackError('Cuejack did not answer'));await none('the second failed');await p.evaluate(()=>window.cuejackError(''));
  await one();await p.evaluate(()=>window.cuejackError('Cuejack did not answer'));await none('a failure takes the line out');await p.evaluate(()=>window.cuejackError(''));
  // A slow answer takes nothing from the 6 s: they start when Undo can be pressed.
  await show(model);await btn('Hide Tabit').focus();await p.keyboard.press('Enter');await clear();await busy(true);await p.clock.runFor(6500);await p.evaluate(m=>window.cuejackUpdate(m),scenes.one);await p.clock.runFor(6500);assert.equal(await btn('Undo').isEnabled(),false);
  await busy(false);assert.equal(await focused(),'Undo');await p.clock.runFor(5900);assert.equal(await btn('Undo').isEnabled(),true);await p.clock.runFor(200);await none('6 s after a slow answer');
  // The next hide's offer takes the place of the one before it.
  await one();await btn('Hide Regor').focus();await p.keyboard.press('Enter');await show(scenes.hidden);assert.match(await said(),/^Regor hidden/);await clear();await btn('Undo').click();assert.deepEqual(await sent(),[undone(['s_regor'])]);
  // A long name gives way to Undo.
  {const m=copy(model);for(const r of m.presentation.repositories)for(const w of r.workspaces)for(const a of w.agents)if(a.handle==='s_tabit')a.name=a.label='W'.repeat(128);
   await show(m);await p.locator('.hide-one').nth(1).focus();await p.keyboard.press('Enter');await show(scenes.one);
   for(const n of [btn('Undo'),p.locator('.undo-line .grow')]){const b=await n.boundingBox();assert.ok(b.x>=0&&b.x+b.width<=372&&b.width>20,'outside: '+JSON.stringify(b));}await shot('hidden-long');}
  // ⌘Z in a text field stays the field's.
  await one();await btn('+ New workspace').click();await p.locator('#workspace-path').focus();await p.keyboard.press('Meta+z');assert.equal((await sent()).length,0);await btn('Cancel').click();
  // Only a session in the fold has Hide on its page; Home then has the line.
  await show(model);await row('Release notes').locator('.agent-open').click();assert.equal(await btn('Hide').count(),0,'it has work');await btn('‹ Home').click();
  await row('Tabit').locator('.agent-open').click();assert.equal(await btn('Hide').getAttribute('class'),null);await shot('page');
  await clear();await btn('Hide').click();assert.deepEqual(await sent(),[{action:'hide',ids:['s_tabit']}]);await show(scenes.one);assert.match(await said(),/^Tabit hidden/);
  await line.click();assert.ok(await p.evaluate(()=>document.querySelector('.other .stopped-group').firstChild.classList.contains('undo-line')),'above the closed line');
  // The line stays when its list left Home.
  {const m=copy(scenes.one);m.machines=[];m.presentation.repositories=m.presentation.repositories.slice(0,1);m.presentation.other=[];await show(m);assert.equal(await p.locator('.other .label').innerText(),'LOBBY');assert.match(await said(),/^Tabit hidden/);await p.clock.runFor(6100);assert.equal(await p.locator('.other').count(),0,'an empty Lobby is gone');}
  // A project folds its own.
  await show(model);const proj=p.locator('.project .stopped-toggle');assert.equal(await proj.innerText(),'1 not heard from in a day');await proj.click();await p.locator('.project').getByRole('button',{name:/^Hide Old spike/}).focus();await p.keyboard.press('Enter');
  await show(scenes.project);assert.match(await p.locator('.project .undo-line').innerText(),/^Old spike/);
  {const m=copy(scenes.project);m.presentation.repositories=m.presentation.repositories.slice(1);await show(m);await p.waitForFunction(()=>!document.querySelector('#main [inert]'));assert.match(await said(),/^Old spike hidden/);await p.clock.runFor(6100);}
  // A paired Mac out of the filter takes its Lobby rows with it; this Mac's stay.
  await show(model);const mac=async()=>{await p.locator('[data-filter=button]').click();await p.locator(`.mi[data-machine="${model.machines[0].machineId}"]`).click();await p.locator('.scrim').click({position:{x:200,y:600}});},all=await names('.other');assert.ok(all.includes('Trip plan'));
  await mac();const here=await names('.other');assert.ok(here.includes('Atlas')&&!here.includes('Trip plan'),'without the paired Mac: '+here);await mac();assert.deepEqual(await names('.other'),all);
  // Only a paired Mac's: the same line, no Hide.
  const far=copy(model);far.presentation.repositories=[];far.presentation.other=[];await show(far);assert.equal(await line.innerText(),'2 not heard from in a day');await line.click();
  assert.equal(await p.locator('.other').getByRole('button',{name:/Hide/}).count(),0);assert.deepEqual(await names('.other'),['Trip plan','Sadr','Menkar']);await shot('paired');
  await c.close();
 }}finally{await browser.close();}
 console.log('quiet-render: OK');
})().catch(e=>{console.error(e);process.exitCode=1;});
