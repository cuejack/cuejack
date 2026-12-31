// Settings' first page and its pages in their states: node settings-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR, where
// DIR has popover.json of TestPopoverPresentationFixture. The real embedded page in headless Chromium; no daemon. The
// pictures are DIR/menubar-settings-*.png.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url;
const [pw,executablePath,dir]=process.argv.slice(2),{chromium}=require(pw),base=JSON.parse(fs.readFileSync(path.join(dir,'popover.json'),'utf8'));
const clone=x=>JSON.parse(JSON.stringify(x)),pages=['agents','macs','outside','tasks','look','notify','about'];
const change=f=>{let m=clone(base);m.conflicts=[];m.devices=[{id:'d1',name:'iPhone',createdAt:'2026-10-20T08:00:00Z'}];m.version='26.1227.1-beta';
 m.mcp={note:'Use Cuejack from your coding agent.',clients:[{client:'codex',name:'Codex',where:'config.toml',text:'[mcp_servers.cuejack]\ncommand = "cuejack"'},{client:'cursor',name:'Cursor',where:'mcp.json',text:'{"mcpServers":{}}'}]};
 m.macs=m.macs.filter(x=>x.this||x.tone==='ok');f?.(m);return m;};
const macs=(m,n)=>{let one=base.macs.find(x=>x.tone==='ok');m.macs=n?[base.macs.find(x=>x.this),...Array.from({length:n-1},(_,i)=>({...one,ref:'pair_'+i,name:'MacBook '+(i+1)}))]:undefined;};
const long='把花园的浇水日程改成按星期几排列显示的那台放在后屋里的工作室电脑',states={
 good:change(),
 nophone:change(m=>{m.noPhoneApp=true;m.devices=[];}),nophone0:change(m=>{m.noPhoneApp=true;macs(m,0);m.devices=[];m.directAddress='';}),
 macs0:change(m=>{macs(m,0);m.devices=[];}),macs1:change(m=>macs(m,1)),macs10:change(m=>macs(m,10)),
 long:change(m=>{m.here=long;m.version='26.1227.1-beta-1234-g0123456789ab-dirty-with-a-long-name';m.macs[1].name='Studio Mac Pro in the back office, build';m.devices[0].name=long;m.directAddress='http://studio-mac-pro-in-the-back-office-upstairs.example.ts.net:8765';
  m.grants=[{id:'g',name:'ChatGPT for the whole team at the long company name',risky:'never',allMacs:true,used:'used 2 min ago'}];m.setup.integrations.push({harness:'another',name:'Another coding agent with a long name',state:'current',delivery:'pull'});}),
 unread:change(m=>{m.unread=['settings','macs','grants','devices','setup','service'];}),
 offline:change(m=>Object.assign(m,{online:false,statusRead:false,stale:true,lastRead:'2026-10-11T06:02:00Z',serviceControls:{install:false,start:true}})),
 two:change(m=>{m.setup.integrations[1].state='outdated';m.setup.permissions.folders[2].state='unreadable';}),
 fix:change(m=>{m.setup.integrations[0].state='foreign';m.setup.integrations[1].state='outdated';m.setup.adapters.current='set-old';m.setup.permissions.folders[2].state='denied';m.status.keepAwake={setting:'onPower',state:'failed: caffeinate ended'};})};
const fixes={good:0,nophone:0,nophone0:0,macs0:0,macs1:0,macs10:0,long:0,unread:0,offline:1,two:2,fix:5};
(async()=>{const browser=await chromium.launch({executablePath});try{await Promise.all(['dark','light'].map(async colorScheme=>{
 const c=await browser.newContext({viewport:{width:380,height:720},colorScheme,reducedMotion:'reduce'});
 async function open(m){const p=await c.newPage();p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});
  await p.goto(pageURL);await p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);},m);await p.locator('[data-tab=settings]').click();return p;}
 const on=p=>p.evaluate(()=>{const n=document.activeElement,d=n.dataset;return d.settingsTitle!==undefined?'title':d.page??d.info??d.copy??n.tagName;});
 for(const [state,m] of Object.entries(states)){const p=await open(m);
  const shot=async name=>{await p.evaluate(()=>Promise.all(document.getAnimations().map(a=>a.finished)));assert.deepEqual(await p.evaluate(()=>{const m=document.getElementById('main');return [...m.querySelectorAll('*')].filter(n=>{const r=n.getBoundingClientRect();return r.width&&(r.left<0||r.right>380.5);}).map(n=>n.className||n.tagName);}),[],state+' '+name+': outside the popover');
   await p.screenshot({path:path.join(dir,`menubar-settings-${name}-${state}-${colorScheme}.png`)});};
  // The badge counts what the page asks to fix: its amber lines and the daemon's line under the tabs.
  assert.equal(await p.locator('.pagerow.warn').count()+await p.locator('.stopped-line').count(),fixes[state],state);assert.equal(await p.locator('.tab-badge').count()?Number(await p.locator('.tab-badge').innerText()):0,fixes[state],state+': the badge');
  if(state!=='fix')assert.equal(await p.evaluate(()=>{const m=document.getElementById('main');return m.scrollHeight<=m.clientHeight;}),true,state+': the first page scrolls');
  await shot('first');
  for(const id of pages){await p.locator(`[data-page="${id}"]`).click();assert.equal(await p.locator('h2').innerText(),await p.evaluate(id=>({agents:'Agents',macs:model.noPhoneApp?'Macs':'Macs and phones',outside:'Outside agents',tasks:'Tasks',look:'Appearance',notify:'Notifications',about:'About'})[id],id));
   if(id==='agents')for(const d of await p.locator('main>.group>.item>details>summary').all())await d.click();await shot(id);await p.getByRole('button',{name:'Back to Settings'}).click();}
  await p.close();}
 // By the keyboard alone: Return opens a row's page with the focus on its title, Escape and Back give it back to the row.
 const p=await open(states.good);
 for(const [i,id] of pages.entries()){await p.locator(`[data-page="${id}"]`).focus();await p.keyboard.press('Enter');assert.equal(await on(p),'title',id);
  // A poll that changes the page keeps the focus.
  await p.evaluate(m=>window.cuejackUpdate(m),{...states.good,agents:i+20});assert.equal(await on(p),'title',id+' after a poll');
  if(i%2)await p.keyboard.press('Escape');else{await p.keyboard.press('Shift+Tab');await p.keyboard.press('Enter');}assert.equal(await on(p),id,'the focus comes back to '+id);}
 // Of two equal buttons the one that had it, also when its words change.
 {const f=await open(states.fix);await f.locator('[data-page="claude"]').click();await f.keyboard.press('Enter');await f.evaluate(()=>window.cuejackCopied(true));assert.equal(await on(f),'fix:claude');assert.equal(await f.evaluate(()=>document.activeElement.getAttribute('aria-label')),'Copied');await f.close();}
 // The same words on two items: a poll keeps the focus on its item, and Return acts on it. When the item is gone the
 // focus goes to the title and Return does nothing.
 {const conflict=k=>({key:'machineNames/'+k,setting:'Name of Studio',mine:k,new:'Studio',from:'Studio',when:'just now'}),studio=ref=>({...base.macs.find(x=>x.tone==='ok'),ref,name:'Studio'}),folder=name=>({name,state:'denied',pane:'x-apple.systempreferences:'+name,uses:[]});
  const m=change(m=>{m.conflicts=[conflict('a'),conflict('b')];m.macs=[base.macs[0],studio('p1'),studio('p2')];m.setup.permissions.folders=[folder('One'),folder('Two')];}),s=await open(m);
  const sent=()=>s.evaluate(()=>calls.splice(0)),poll=x=>s.evaluate(m=>{calls.length=0;window.cuejackUpdate(m);},x);await s.locator('[data-page=macs]').click();await s.locator('.sync-toggle').click();
  await s.locator('[data-action=sync-use-mine]').nth(1).focus();await poll({...m,agents:77});await s.keyboard.press('Enter');assert.deepEqual(await sent(),[{action:'sync-use-mine',key:'machineNames/b'}]);
  await poll({...m,conflicts:[conflict('a')]});await s.keyboard.press('Enter');assert.deepEqual(await sent(),[]);assert.equal(await on(s),'title');
  await s.locator('[data-mac=p2] .mac-name').focus();await poll({...m,macs:[base.macs[0],studio('p2'),studio('p1')]});await s.keyboard.press('Enter');assert.equal(await s.evaluate(()=>document.activeElement.dataset.draft),'rename:p2');
  // Escape from Cancel ends the edit only.
  await s.keyboard.press('Tab');await s.keyboard.press('Escape');assert.equal(await s.locator('h2').innerText(),'Macs and phones');assert.equal(await s.evaluate(()=>document.activeElement.dataset.target),'p2','back on the name');
  await s.keyboard.press('Escape');await s.locator('[data-page=agents]').click();await s.locator('[data-action=open-pane]').nth(1).focus();await poll({...m,agents:78});await s.keyboard.press('Enter');assert.deepEqual((await sent()).map(c=>c.text),['x-apple.systempreferences:Two']);
  // One click on a row while the name is edited opens its page.
  await s.keyboard.press('Escape');for(const id of ['tasks','agents','macs']){await s.locator('.field-name').click();await s.locator('[data-name=this] input').waitFor();await s.locator(`[data-page=${id}]`).click();assert.equal(await s.locator('h2').count(),1,id);await s.keyboard.press('Escape');}
  await s.close();}
 // A long volume name with a quotation mark: one line, its whole name for VoiceOver, there and back.
 {const name='Volume "Studio" '+'long name '.repeat(8).trim(),v=await open(change(m=>{m.setup.permissions.folders.push({name,state:'unreadable',pane:'x-apple.systempreferences:v',uses:[]});m.setup.integrations[1].state='outdated';m.macs[1].name='花'.repeat(40);})),fix=v.getByRole('button',{name:name+' cannot be read, Fix',exact:true});
  assert.ok((await fix.boundingBox()).height<=42);assert.ok(await v.evaluate(()=>{const m=document.getElementById('main');return m.scrollHeight<=m.clientHeight;}));await v.screenshot({path:path.join(dir,`menubar-settings-fix-long-${colorScheme}.png`)});
  await fix.focus();await v.keyboard.press('Enter');assert.equal(await v.evaluate(()=>document.activeElement.dataset.target),name);await v.keyboard.press('Escape');assert.equal(await v.evaluate(()=>document.activeElement.getAttribute('aria-label')),name+' cannot be read, Fix');
  // A name of 40 wide characters stays inside.
  await v.locator('[data-page=macs]').click();assert.ok(await v.evaluate(()=>{const m=document.getElementById('main');return m.scrollWidth<=m.clientWidth;}),'a wide name widens the page');await v.screenshot({path:path.join(dir,`menubar-settings-wide-name-${colorScheme}.png`)});await v.close();}
 // Save, Cancel and Retry keep the focus through polls and still act; an edit whose Mac is gone leaves Escape to the page.
 for(const target of ['Save','Cancel','Retry','removed']){const studio=ref=>({...base.macs.find(x=>x.tone==='ok'),ref,name:'Studio'}),m=change(m=>{m.macs=[base.macs[0],studio('pair_a'),studio('pair_b')];if(target==='Retry')m.unread=['settings'];}),e=await open(m);
  if(target==='Retry')await e.locator('main [data-action=refresh]').focus();
  else{await e.locator('[data-page=macs]').click();await e.locator('[data-mac=pair_b] button').click();await e.locator('.rename input').fill('Work');if(target==='removed')m.macs.pop();else{await e.keyboard.press('Tab');if(target==='Save')await e.keyboard.press('Tab');}}
  await e.evaluate(()=>calls.length=0);for(const agents of [81,82])await e.evaluate(m=>window.cuejackUpdate(m),{...m,agents});
  if(target!=='removed')assert.equal(await e.evaluate(()=>document.activeElement.textContent),target,'after two polls');await e.keyboard.press(target==='removed'?'Escape':'Enter');const sent=await e.evaluate(()=>calls);
  if(target==='Save')assert.deepEqual(sent,[{action:'machine-rename',id:'pair_b',text:'Work'}]);if(target==='Cancel')assert.equal(await e.locator('.rename').count(),0);if(target==='Retry')assert.deepEqual(sent,[{action:'refresh'}]);if(target==='removed')assert.equal(await e.locator('[data-page=macs]').count(),1,'one Escape leaves');await e.close();}
 // A taken port: a line on the first page, and on its page what to do, with the command to copy.
 for(const [setting,page,flag] of [['remoteMCPPort','outside','--remote-mcp-port'],['ownerWebPort','macs','--owner-web-port']]){const t=await open(change(m=>{m.status.portsTaken=[{setting,port:7420}];}));
  assert.equal(await t.locator('.tab-badge').innerText(),'1');await t.getByRole('button',{name:'Another program has port 7420, Fix',exact:true}).click();assert.equal(await t.locator('h2').count(),1);assert.equal(await on(t),'fix:port:'+setting);
  assert.ok((await t.locator('.fixline code').innerText()).endsWith(' admin settings '+flag+' PORT'));assert.equal(await t.locator(`[data-group=${page==='outside'?'connected':'devices'}]`).count(),1);
  assert.ok(await t.evaluate(()=>{const m=document.getElementById('main');return m.scrollWidth<=m.clientWidth;}));await t.locator('.fixline').scrollIntoViewIfNeeded();await t.screenshot({path:path.join(dir,`menubar-settings-port-${page}-${colorScheme}.png`)});await t.close();}
 // The open page is there again when the popover opens again, and after another tab.
 await p.keyboard.press('Enter');await p.evaluate(()=>{window.cuejackShown(false);window.cuejackShown(true);});assert.equal(await p.locator('h2').innerText(),'About');
 await p.locator('[data-tab=ws]').click();await p.locator('[data-tab=settings]').click();assert.equal(await p.locator('h2').innerText(),'About');
 // Escape first ends an edit, and a sheet's Escape is the sheet's.
 await p.keyboard.press('Escape');await p.locator('[data-page=macs]').click();await p.getByRole('button',{name:'Rename MacBook Pro'}).click();await p.keyboard.press('Escape');assert.equal(await p.locator('h2').count(),1,'the edit ends, the page stays');
 await p.evaluate(()=>window.cuejackAsk({id:'1',title:'Revoke “iPhone”?',act:'Revoke',danger:true}));await p.keyboard.press('Escape');assert.equal(await p.locator('h2').count(),1,'Escape on a sheet is Cancel');
 await p.keyboard.press('Escape');assert.equal(await p.locator('h2').count(),0);
 // On the first page Escape is left to the popover, which closes.
 assert.equal(await p.evaluate(()=>document.body.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}))),true);
 // The accessible names: a row says its state, the title is a heading.
 await p.getByRole('button',{name:'Tasks, Kept 7 days',exact:true}).click();await p.getByRole('heading',{name:'Tasks',exact:true}).waitFor();
}));console.log('PASS: Settings pages');}finally{await browser.close();}})().catch(e=>{console.error(e);process.exit(1);});
