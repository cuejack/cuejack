// Optional visual proof: node render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS FIXTURE OUTPUT_DIR
// No GUI, live daemon, harness, network fetch, or native bridge effects.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url,auroraBehind=require('./aurora-check.cjs');
const [pw,executablePath,fixture,output]=process.argv.slice(2);
if(!output)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS FIXTURE OUTPUT_DIR');
const {chromium}=require(pw);
// Scrolling, also after a wheel at main's end.
const pageStill=async(page,where,overflows)=>{
 if(overflows)assert.ok(await page.evaluate(()=>{const m=document.getElementById('main');return m.scrollHeight>m.clientHeight;}),where+': the fixture overflows main');
 await page.mouse.move(190,400);for(let i=0;i<8;i++)await page.mouse.wheel(0,2000);
 const doc=await page.evaluate(()=>{const d=document.scrollingElement;return {scrollHeight:d.scrollHeight,clientHeight:d.clientHeight,scrollTop:d.scrollTop};});
 assert.deepEqual(doc,{scrollHeight:doc.clientHeight,clientHeight:doc.clientHeight,scrollTop:0},where+': the page itself scrolls');
 await page.evaluate(()=>document.getElementById('main').scrollTop=0);
};
// Approved action/state forms: use the same embedded page and bridge stub.
async function formScreens(c,base,colorScheme){
 const out=output,clone=x=>JSON.parse(JSON.stringify(x));
 async function scene(name,m,tab='ws',act){let p=await c.newPage();p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);await p.evaluate(m=>window.cuejackUpdate(m),m);let [at,page]=tab.split('/');await p.locator(`[data-tab="${at}"]`).click();if(page)await p.locator(`[data-page="${page}"]`).click();if(act)await act(p);await p.evaluate(()=>document.getElementById('main').scrollTop=0);let n=await p.evaluate(()=>{let m=document.getElementById('main');return Math.ceil(m.scrollHeight/m.clientHeight);});for(let i=0;i<n;i++){await p.evaluate(i=>{let m=document.getElementById('main');m.scrollTop=i*m.clientHeight;},i);await p.screenshot({path:path.join(out,`${name}${i?'-'+(i+1):''}-${colorScheme}.png`)});}await p.close();}
 await scene('new-workspace',clone(base),'ws',p=>p.getByRole('button',{name:'+ New workspace',exact:true}).click());
 for(const which of ['new','join','open','seat'])await scene('tables-'+which,clone(base),'ws',async p=>{if(which==='new'||which==='join')await p.locator('section.tables').getByRole('button',{name:which==='new'?'New':'Join',exact:true}).click();else{for(const r of await p.locator('[data-table]').all())await r.click();if(which==='seat')for(const r of await p.getByRole('button',{name:'Seat an agent',exact:true}).all())await r.click();}});
 let m=clone(base);m.presentation.tables=[];await scene('tables-empty',m);
 m=clone(base);m.invitation={table:'Audit table',code:'cjt2.synthetic-invitation',expiresAt:'2026-11-01T10:00:00Z',qr:['1111111','1000001','1011101','1010101','1011101','1000001','1111111']};await scene('invitation',m);await scene('invitation-code',m,'ws',async p=>{let d=p.getByText('Show code',{exact:true});if(await d.count())await d.click();});
 m=clone(base);m.status.devices=[];m.status.connections=[{code:'548912',client:'ChatGPT'}];await scene('connection',m);await scene('connection-info',m,'ws',p=>p.getByRole('button',{name:'What it can do',exact:true}).click());
 m=clone(base);m.status.devices=[];await scene('paired-confirmation',m,'ws',async p=>{await p.evaluate(m=>window.cuejackUpdate(m),{...m,status:{...m.status,devices:[{id:'device',name:'Audit iPhone'}]}});});
 m=clone(base);m.devices=[{id:'device',name:'Audit iPhone',createdAt:'2026-10-31T08:00:00Z'}];m.grants=[{id:'g',name:'ChatGPT',line:'All my Macs · agents decide · used 2 min ago',used:'used 2 min ago',wakes:'MCP events · last wake 2 min ago',risky:'agents',allMacs:true}];m.status.cloudURL='https://relay.example.test/mcp/synthetic';m.settings.cloudIngress=true;m.settingsRead=true;m.status.keepAwake={setting:'onPower',state:'holding'};
 m.mcp={note:'Use Cuejack from your coding agent.',clients:[{client:'codex',name:'Codex',where:'config.toml',text:'[mcp_servers.cuejack]\ncommand = "cuejack"\nargs = ["mcp"]'},{client:'claude',name:'Claude Code',where:'.mcp.json',text:'{"mcpServers":{"cuejack":{"command":"cuejack","args":["mcp"]}}}'}]};
 await scene('settings-forms',m,'settings/outside');
 await scene('pairing-no-relay',{...m,pairingError:'The relay relay.example.dev does not answer. No code was made.'},'settings/macs',p=>p.locator('[data-pairing="failed"]').scrollIntoViewIfNeeded());
 await scene('pairing-code',{...m,pairing:{code:'ABCDE-FGHIJ-KLMNO-PQRST-UVWXY-Z',expiresAt:'2026-11-01T10:10:00Z',text:'cjp2.synthetic',relay:'relay.example.dev',qr:['1111111','1000001','1011101','1010101','1011101','1000001','1111111']}},'settings/macs',p=>p.locator('[data-pairing-text]').scrollIntoViewIfNeeded());
 for(const page of ['agents','macs','outside','look','notify','about'])await scene('settings-expanded-'+page,m,'settings/'+page,async p=>{for(const d of await p.locator('summary').all())await d.click();for(const b of await p.locator('[data-info]').all())await b.click();});
 await scene('awake-info',m,'settings',p=>p.getByRole('button',{name:'About Keep awake',exact:true}).click());
 await scene('copy-failure',m,'settings/agents',async p=>{await p.locator('[data-disclosure="connect"] summary').click();await p.evaluate(()=>{copying='codex';window.cuejackCopied(false)});});
 await scene('copy-success',m,'settings/agents',async p=>{await p.locator('[data-disclosure="connect"] summary').click();await p.evaluate(()=>{copying='codex';window.cuejackCopied(true)});});

}
// The checks on a whole page.
async function pageChecks(page,where){
    // Check the complete DOM, including content below the settings scroll fold.
    const violations=await page.evaluate(()=>Array.from(document.querySelectorAll('#app *')).filter(n=>n.childNodes.length&&getComputedStyle(n).display!=='none').flatMap(n=>{
     const style=getComputedStyle(n),ownText=Array.from(n.childNodes).filter(c=>c.nodeType===Node.TEXT_NODE).map(c=>c.textContent).join('').trim();
     if(!ownText)return[];
     const errors=[];
     // The Tokens figure's sizes.
     if(!['11px','12px','13px','14px','15px'].includes(style.fontSize)&&!(n.matches('.task-title')&&style.fontSize==='17px')&&!(n.matches('.brand')&&style.fontSize==='19px')&&!(n.matches('.proj-name')&&style.fontSize==='18px')&&!(n.matches('.tfig')&&['24px','31px','40px'].includes(style.fontSize)))errors.push('size '+style.fontSize+' '+ownText);
     if(!['400','500','600','700'].includes(style.fontWeight))errors.push('weight '+style.fontWeight+' '+ownText);
     // The headings' font at its two sizes, and nowhere else.
     if(style.fontFamily.includes('Grenze Gotisch')!==n.matches('.brand,.proj-name.letters')||n.matches('.brand,.proj-name.letters')&&(style.fontWeight!=='600'||style.fontSize!==(n.matches('.brand')?'19px':'18px')))errors.push('letters '+style.fontSize+' '+style.fontWeight+' '+ownText);
     // Monospace only for numbers ("—" when unknown), times, versions, commands (the MCP configuration), states
     // and caps labels, and the now strip;
     // names and prose stay in the text font.
     const mono=style.fontFamily.includes('monospace'),name=n.closest('.agent-name,.name,.repo-title,.provider-name,.t,.activity,.reason,.plan');
     if(mono&&(name&&!/^\d+(?::\d+)?%?$/.test(ownText)||!n.matches('.label,.glabel,.version,code,pre[data-mcp-config],#now *')&&!/\d|^—$|^[A-Z][A-Z ·]*$|^[a-z-]+$/.test(ownText)))errors.push('mono '+ownText);
     if(n.scrollWidth>n.clientWidth+1&&!n.matches('.rowstate,.activity,.agent-name,.repo-title,.src-name,.filter-label,.mi-label,.need-summary,.mach,.sr'))errors.push('overflow '+ownText);
     return errors;
    }));
    assert.deepEqual(violations,[],where+' typography or clipping');
    // WCAG AA for small text: every enabled text (a stopped daemon's dimmed view is inactive), through ancestor opacity, on the
    // nearest painted background (the dimmed rows, warning labels and states).
    const contrast=await page.evaluate(()=>{
     const rgba=c=>{const m=c.match(/[\d.]+/g).map(Number);return {r:m[0],g:m[1],b:m[2],a:m.length>3?m[3]:1};};
     const lum=c=>[c.r,c.g,c.b].map(v=>{v/=255;return v<=0.03928?v/12.92:((v+0.055)/1.055)**2.4;}).reduce((s,v,i)=>s+v*[0.2126,0.7152,0.0722][i],0);
     return Array.from(document.querySelectorAll('#app *')).filter(n=>getComputedStyle(n).display!=='none'&&!n.closest(':disabled')&&!n.closest('[inert]')&&Array.from(n.childNodes).some(c=>c.nodeType===Node.TEXT_NODE&&c.textContent.trim())).flatMap(n=>{
      let bg=null,alpha=1;for(let p=n;p;p=p.parentElement){const st=getComputedStyle(p);alpha*=Number(st.opacity);if(!bg){const b=rgba(st.backgroundColor);if(b.a>0)bg=b;}}
      bg=bg||rgba(getComputedStyle(document.body).backgroundColor);
      const fg=rgba(getComputedStyle(n).color),a=fg.a*alpha,mix=k=>fg[k]*a+bg[k]*(1-a),shown={r:mix('r'),g:mix('g'),b:mix('b')};
      const [hi,lo]=[lum(shown),lum(bg)].sort((x,y)=>y-x),ratio=(hi+0.05)/(lo+0.05);
      // Text at opacity 0 (the ⋯ of a row that is not hovered) shows nothing to read.
      return ratio<4.5&&a>0?[n.textContent.trim().slice(0,40)+' '+ratio.toFixed(2)]:[];
     });
    });
    assert.deepEqual(contrast,[],where+' small-text contrast below 4.5:1');
}
// Reads over a good list: the reading form moves nothing, a failed read keeps the list, and a routine poll changes no
// pixel, focus, hover, selection or scroll.
async function readsPass(c,base,colorScheme){
 const p=await c.newPage(),good={...JSON.parse(JSON.stringify(base)),statusRead:true,online:true,reading:false,stale:false,lastRead:'2026-11-01T01:00:00Z'},update=m=>p.evaluate(m=>window.cuejackUpdate(m),m);p.on('pageerror',e=>{throw e;});
 await p.emulateMedia({reducedMotion:'reduce'});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});await p.goto('file://'+path.join(__dirname,'index.html'));
 await update(good);await p.evaluate(()=>window.cuejackShown(true));await p.locator('[data-tab="ws"]').click();
 const boxes=()=>p.evaluate(()=>['header','#machines','.filter-label','#main'].map(s=>{const r=document.querySelector(s).getBoundingClientRect();return s+' '+[r.x,r.y,r.width,r.height].join(',');}));
 const names=()=>p.locator('.agent-name').allTextContents(),retry=p.getByRole('button',{name:'Retry daemon read',exact:true}),still=await boxes(),list=await names();assert.ok(list.length);
 // Retry over a good list; then a failed read, whose next read has the reading form too.
 await update({...good,reading:true});assert.deepEqual(await boxes(),still,'the reading form moves the page');assert.deepEqual(await names(),list);
 assert.equal(await p.locator('#counts').innerText(),'—');assert.equal(await p.locator('#daemon .spinner').count(),1);assert.equal(await retry.isDisabled(),true);
 await update({...good,statusRead:false,stale:true,readFault:'slow'});const failed={...good,statusRead:false,stale:true,readFault:'slow'},at=await boxes();assert.deepEqual(await names(),list,'a failed read keeps the list');await update({...failed,reading:true});assert.deepEqual(await boxes(),at,'a read after a failed one moves the page');await update(failed);assert.equal(await p.locator('#daemon .spinner').count(),1);
 await retry.click();assert.equal(await p.evaluate(()=>calls.at(-1).action),'refresh');
 await update(good);await p.evaluate(()=>{const m=document.getElementById('main');m.scrollTop=40;m.firstElementChild.dataset.mark='kept';document.querySelector('[data-project]').focus({preventScroll:true});const r=document.createRange();r.selectNodeContents(document.querySelector('.agent-name'));getSelection().addRange(r);});
 const row=await p.locator('button.agent-open').first().boundingBox();await p.mouse.move(row.x+row.width/2,row.y+row.height/2);
 const look=async()=>({shot:(await p.screenshot()).toString('base64'),...await p.evaluate(()=>({scroll:document.getElementById('main').scrollTop,kept:!!document.querySelector('[data-mark=kept]'),focus:document.activeElement?.dataset?.project||'',hover:document.querySelector('button.agent-open:hover')?.textContent||'',selection:String(getSelection())}))});
 const quiet=await look();assert.ok(quiet.kept&&quiet.focus&&quiet.hover&&quiet.selection&&quiet.scroll===40,'the heartbeat check has its state');
 await update({...good,lastRead:'2026-11-01T01:00:05Z'});const after=await look();for(const k of Object.keys(quiet))assert.equal(after[k],quiet[k],'a heartbeat changed '+k);
 await p.close();
}
// The Settings pass, through the real page and bridge stub, with a shot of each.
async function settingsPass(c,base,colorScheme){
 const clone=x=>JSON.parse(JSON.stringify(x));
 async function open(m,tab='settings',page=''){let p=await c.newPage();p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);await p.evaluate(m=>window.cuejackUpdate(m),m);await p.locator(`[data-tab="${tab}"]`).click();if(page)await p.locator(`[data-page="${page}"]`).click();return p;}
 const go=async(p,page)=>{if(await p.locator('[data-settings-title]').count())await p.keyboard.press('Escape');await p.locator(`[data-page="${page}"]`).click();};
 const last=p=>p.evaluate(()=>calls.at(-1));
 async function shots(p,name){await pageChecks(p,colorScheme+'/'+name);await p.evaluate(()=>document.getElementById('main').scrollTop=0);let n=await p.evaluate(()=>{let m=document.getElementById('main');return Math.ceil(m.scrollHeight/m.clientHeight);});for(let i=0;i<n;i++){await p.evaluate(i=>{let m=document.getElementById('main');m.scrollTop=i*m.clientHeight;},i);const f=path.resolve(output,`${name}${i?'-'+(i+1):''}-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);}}
 const at=async(p,sel)=>{await p.evaluate(sel=>{const m=document.getElementById('main'),n=document.querySelector(sel);m.scrollTop+=n.getBoundingClientRect().top-m.getBoundingClientRect().top-40;},sel);};
 const shot=async(p,name)=>{await pageChecks(p,colorScheme+'/'+name);const f=path.resolve(output,`${name}-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);};
 // The first page's rows, then what each page holds.
 let m=clone(base);m.status.devices=[];m.devices=[{id:'d1',name:'Audit iPhone',createdAt:'2026-10-20T08:00:00Z'}];
 let p=await open(m);
 assert.deepEqual(await p.locator('.glabel').allTextContents(),['This Mac']);assert.deepEqual(await p.locator('[data-page] .t').allTextContents(),['Agents','Macs and phones','Outside agents','Tasks','Appearance','Notifications','About']);
 for(const gone of ['Only I can decide','A task fails','Older activity is deleted once a day','Notify me when','Integrations','Executors may delegate'])assert.equal(await p.getByText(gone,{exact:true}).count(),0,gone+' is gone');
 await go(p,'about');assert.equal(await p.getByText(m.service,{exact:true}).count(),0,'the service line is behind the (i)');
 await go(p,'macs');assert.equal(await p.getByText('Paired Oct 20',{exact:true}).count(),1,'menubar.R85: the pairing day');
 await go(p,'about');await p.getByRole('button',{name:'About the daemon',exact:true}).click();assert.equal(await p.getByText(m.service,{exact:true}).isVisible(),true);
 await go(p,'notify');await p.getByRole('button',{name:'About notifications',exact:true}).click();assert.match(await p.locator('#help-notify').innerText(),/a task fails.*None while this popover is open/s);
 await p.keyboard.press('Escape');
 // The name.
 await p.evaluate(()=>document.getElementById('main').scrollTop=0);
 await p.getByRole('button',{name:'Rename Basement Mac mini',exact:true}).click();let input=p.getByRole('textbox',{name:'Name of this Mac',exact:true});
 assert.equal(await input.getAttribute('placeholder'),m.host);assert.equal(await input.inputValue(),'Basement Mac mini');assert.equal(await p.evaluate(()=>document.activeElement.dataset.draft),'rename:name');
 await input.fill('Basement Mac mini — build and review host');assert.equal(await p.getByText('At most 40 characters',{exact:true}).isVisible(),true);let before=(await p.evaluate(()=>calls.length));await input.press('Enter');assert.equal(await p.evaluate(()=>calls.length),before,'a long name is not sent');await shot(p,'settings-name-long');
 await input.fill('Studio mini');await shot(p,'settings-name-edit');await input.press('Enter');assert.deepEqual(await last(p),{action:'machine-rename',text:'Studio mini'});
 assert.equal(await p.locator('[data-name="this"] .spinner').count(),1,'saving shows a spinner');await shot(p,'settings-name-saving');
 assert.equal(await p.getByRole('button',{name:/^Rename Basement Mac mini/}).count(),1,'this Mac renames only here');
 await p.evaluate(()=>window.cuejackError('A display name is 1 to 40 characters on one line, without space at either end.'));assert.equal(await p.locator('[data-name="this"] .spinner').count(),0,'a refusal ends the spinner');await p.close();
 // Also without a pairing (no My Macs).
 m=clone(base);m.macs=[];m.machines=[];m.here=m.host;p=await open(m);await p.getByRole('button',{name:'Rename '+m.host,exact:true}).click();assert.equal(await p.getByRole('textbox',{name:'Name of this Mac'}).inputValue(),'');assert.equal(await p.locator('[data-group="macs"]').count(),0);await shot(p,'settings-name-unpaired');await p.close();
 // Keep awake.
 for(const [name,setting,state,word,checked] of [['on','onPower','holding','On power',true],['off','off','off','Off',false],['turning-on','onPower','off','Turning on',true],['failed','onPower','failed: caffeinate exited: signal: killed','Not holding · retrying',true],['unsupported','onPower','not supported on this system','Not supported on this Mac',true]]){
  m=clone(base);m.settings.keepAwake=setting;m.status.keepAwake={setting,state};p=await open(m);
  const row=p.locator('.item').filter({has:p.getByRole('switch',{name:'Keep awake'})}),sw=row.getByRole('switch',{name:'Keep awake'});
  assert.equal(await row.locator('.rowtext .d').innerText(),word,name);assert.equal(await sw.getAttribute('aria-checked'),String(checked));
  assert.equal(await p.locator('[data-tab="settings"] .tab-badge').count(),name==='failed'?1:0,'menubar.R133: a failed keep-awake counts');
  if(name==='failed'){await p.locator('[data-page="awake"]').click();assert.equal(await p.evaluate(()=>document.activeElement.dataset.info),'awake','its line opens the reason');assert.equal(await p.getByText('Not holding: caffeinate exited: signal: killed',{exact:true}).isVisible(),true);}
  if(name==='on'||name==='off'){await sw.click();assert.deepEqual(await last(p),{action:'keep-awake',value:!checked,revision:1});}
  if(name==='unsupported')assert.equal(await sw.isDisabled(),true);
  await shot(p,'settings-awake-'+name);await p.close();}
 // Agents with rows to fix: a line on the first page for each, the badge the same number.
 m=clone(base);m.setup.integrations[1].state='outdated';const downloads=m.setup.permissions.folders.find(f=>f.name==='Downloads');downloads.state='denied';m.setup.permissions.folders.find(f=>f.name==='Documents').state='waiting';p=await open(m);
 assert.equal(await p.locator('[data-tab="settings"] .tab-badge').innerText(),'2');assert.deepEqual(await p.locator('.pagerow.warn .t').allTextContents(),['Codex is out of date','Downloads is not allowed']);assert.equal(await p.locator('[data-page="agents"] .rowstate').innerText(),'2 to fix');
 await p.locator('[data-page="codex"]').click();assert.equal(await p.evaluate(()=>document.activeElement.textContent),'Update','its line opens its place');await p.keyboard.press('Escape');assert.equal(await p.evaluate(()=>document.activeElement.dataset.page),'codex');
 await p.locator('[data-page="folder:Downloads"]').click();assert.equal(await p.evaluate(()=>document.activeElement.dataset.action),'open-pane');
 await p.getByRole('button',{name:'Update',exact:true}).click();assert.deepEqual(await last(p),{action:'connect',id:'codex'});
 await p.getByRole('button',{name:'Open Settings',exact:true}).click();assert.deepEqual(await last(p),{action:'open-pane',text:downloads.pane});
 assert.equal(await p.locator('.checking').count(),1,'a waiting check');assert.equal(await p.getByRole('img',{name:'Up to date'}).count(),1,'Claude Code');assert.equal(await p.getByRole('img',{name:'Installed'}).count(),1,'Antigravity has no integration');
 assert.deepEqual(await p.locator('[data-settings-title]~.group .rowtext .d').evaluateAll(n=>n.slice(0,3).map(x=>x.textContent)),['default mode · adapter 0.102.0','Works without asking · adapter 2.6.0','default mode']);assert.equal(await p.getByText(/\bhigh\b/i).count(),0);
 await shot(p,'settings-setup-fix');await p.locator('[data-disclosure="setup-folders"] summary').click();await shot(p,'settings-setup-folders');await p.close();
 // The adapters, and a used folder not checked.
 m=clone(base);m.setup.adapters.current='set-old';m.setup.permissions.folders.find(f=>f.name==='Documents').state='used, not checked';p=await open(m);assert.deepEqual(await p.locator('.pagerow.warn .t').allTextContents(),['The adapters are out of date']);await go(p,'agents');
 await p.locator('[data-fix="adapters"]').getByRole('button',{name:'Update',exact:true}).click();assert.deepEqual(await last(p),{action:'connect',id:'adapters'});
 assert.equal(await p.getByText('1 folder not checked',{exact:true}).count(),1);await p.getByRole('button',{name:'Check',exact:true}).click();assert.deepEqual(await last(p),{action:'setup-check'});await shot(p,'settings-setup-check');await p.close();
 // The daemon updates a part by itself: nothing to fix while it runs; a failure says why beside its button.
 m=clone(base);m.setup.adapters.current='set-old';m.setup.integrations[1].state='outdated';m.setup.updates={done:false,parts:{adapters:{state:'updating'},skill:{state:'left',reason:'someone changed the skill'},claude:{state:'failed',reason:'The update failed: no space left on device'}}};m.setup.integrations[1].skill='outdated';p=await open(m);assert.deepEqual(await p.locator('.pagerow.warn .t').allTextContents(),['Claude Code was not updated','Codex is out of date']);await go(p,'agents');
 assert.equal(await p.locator('[data-fix="adapters"] .checking').innerText(),'Updating');assert.equal(await p.locator('[data-fix="adapters"] button').count(),0);assert.equal(await p.locator('[data-fix=claude] .warn').innerText(),'The update failed: no space left on device');assert.equal(await p.locator('[data-fix=codex] .warn').innerText(),'someone changed the skill');assert.equal(await p.getByRole('button',{name:'Update',exact:true}).count(),2);await shot(p,'settings-updates');await p.close();
 // A damaged skill mark, a disabled plugin and an agent whose command is gone: each reason has its row and something to do.
 m=clone(base);m.setup.updates={done:true,parts:{claude:{state:'failed',reason:'The update failed: x'},skill:{state:'failed',reason:'The update failed: the mark is damaged'}}};Object.assign(m.setup.integrations[0],{state:'disabled',skill:'current'});Object.assign(m.setup.integrations[1],{state:'current',skill:'unreadable: x'});p=await open(m);assert.equal(await p.locator('.pagerow.warn').count(),2);await go(p,'agents');
 assert.equal(await p.locator('[data-fix=claude] code').innerText(),'cuejack integrate claude');assert.equal(await p.locator('[data-fix=claude] .warn').last().innerText(),'The update failed: x');assert.equal(await p.locator('[data-fix=codex] .warn').innerText(),'The update failed: the mark is damaged');assert.equal(await p.locator('[data-fix=codex]').getByRole('button',{name:'Update'}).count(),1);await p.close();
 p=await open(base,'settings','agents');assert.equal(await p.getByRole('button',{name:'Check',exact:true}).count(),0,'no Check without an unchecked folder');assert.equal(await p.locator('[data-fix]').count(),0);await p.close();
 // A part whose read failed.
 m=clone(base);m.unread=['settings','devices'];m.settingsRead=true;p=await open(m);assert.deepEqual(await p.locator('[data-page]').evaluateAll(n=>n.filter(x=>x.querySelector('.rowstate').textContent==='Not read').map(x=>x.dataset.page)),['macs','outside','tasks','look']);await shot(p,'settings-not-read');await go(p,'tasks');
 const cap=p.locator('[data-settings-title]').locator('xpath=preceding-sibling::*').locator('.gcap');assert.equal((await cap.innerText()).replace(/\s+/g,' '),'Not read · Retry');
 assert.equal(await p.getByRole('switch',{name:'Nested delegation'}).getAttribute('aria-checked'),'true','the last value stays');
 await cap.getByRole('button',{name:'Retry'}).click();assert.deepEqual(await last(p),{action:'refresh'});await shot(p,'settings-part-failed');await p.close();
 m=clone(base);m.unread=['settings'];m.settingsRead=false;p=await open(m,'settings','tasks');assert.equal(await p.getByRole('switch',{name:'Nested delegation'}).isDisabled(),true,'menubar.R129');await p.close();
 // Slow: the last view at full brightness, one neutral line with its age; no red, no raw text.
 m=clone(base);Object.assign(m,{statusRead:false,stale:true,readFault:'slow',lastRead:'2026-10-11T06:02:00Z',online:true});
 for(const tab of ['ws','settings']){p=await open(base,tab);await p.evaluate(m=>window.cuejackUpdate(m),m);assert.equal((await p.locator('#notice').innerText()).replace(/\s+/g,' '),'Daemon slow to answer Updated 14:02');assert.equal(await p.locator('#error').innerText(),'');assert.equal(await p.locator('main.stopped').count(),0);await shot(p,'read-slow-'+tab);await p.close();}
 // Stopped: dimmed, actions off, Start in the line.
 m=clone(base);Object.assign(m,{statusRead:false,stale:true,lastRead:'2026-10-11T06:02:00Z',online:false});m.serviceControls={...m.serviceControls,start:true};
 for(const tab of ['ws','settings']){p=await open(base,tab);
  // Settings: a This Mac name edit and the sync conflicts open before the daemon stops.
  if(tab==='settings'){await p.getByRole('button',{name:'Rename Basement Mac mini',exact:true}).click();await p.getByRole('textbox',{name:'Name of this Mac'}).fill('Draft name');}
  await p.evaluate(m=>window.cuejackUpdate(m),m);assert.match(await p.locator('#notice').innerText(),/^Daemon stopped\s*Updated 14:02\s*Start$/);const off=tab==='ws';assert.equal(await p.locator('main.stopped').count(),off?1:0);assert.equal(await p.evaluate(()=>document.getElementById('main').inert),off,'Home is off; Settings keeps its local controls');
  if(!off){
   // Every daemon action while offline, and the open editor's draft.
      const input=p.getByRole('textbox',{name:'Name of this Mac'}),n=await p.evaluate(()=>calls.length);assert.equal(await input.inputValue(),'Draft name');await input.press('Enter');
   assert.equal(await p.evaluate(()=>calls.length),n,'Enter sends nothing offline');assert.equal(await input.inputValue(),'Draft name','the draft stays');await input.press('Escape');
   await go(p,'macs');await p.locator('.sync-toggle').click();for(const b of [p.getByRole('button',{name:'Rename MacBook Pro',exact:true}),p.getByRole('button',{name:/^Use mine for /}).first(),p.getByRole('button',{name:/^Dismiss /}).first(),p.getByRole('button',{name:'Pair a device'})])assert.equal(await b.isDisabled(),true,await b.textContent());
   await go(p,'tasks');assert.equal(await p.getByRole('switch',{name:'Nested delegation'}).isDisabled(),true);
   assert.equal(await p.locator('[data-tab="settings"] .tab-badge').innerText(),'1','the stopped daemon counts');
   await go(p,'about');assert.equal(await p.locator('[data-copy="version"]').isEnabled(),true);await p.locator('[data-copy="version"]').click();assert.deepEqual(await last(p),{action:'copy',text:m.version});
   await p.getByRole('button',{name:'About the daemon'}).click();assert.equal(await p.getByText(m.service,{exact:true}).isVisible(),true);await p.getByRole('button',{name:'About the daemon'}).click();
}
  await p.locator('#notice').getByRole('button',{name:'Start'}).click();assert.deepEqual(await last(p),{action:'service-start'});await shot(p,'read-stopped-'+tab);await p.close();}
 // A first read against a stopped daemon.
 p=await open({status:{repositories:[]},needs:[],settings:{},online:false,stale:true,serviceControls:{install:false,start:true}},'ws');assert.match(await p.locator('#notice').innerText(),/^Daemon stopped\s*Start$/);assert.equal(await p.locator('.noview .spinner').count(),1);assert.equal(await p.evaluate(()=>document.getElementById('main').inert),false);await shot(p,'read-stopped-no-view');await p.close();
 // No view yet: a centered state, never "No workspaces".
 p=await open({status:{repositories:[]},needs:[],settings:{},online:true,reading:false,stale:true,readFault:'slow'},'ws');assert.equal(await p.locator('.noview').innerText(),'Daemon slow to answer');assert.equal(await p.getByText('No workspaces').count(),0);await shot(p,'read-no-view');await p.close();
 // A daemon of another build.
 p=await open({status:{repositories:[]},needs:[],settings:{},online:true,reading:false,stale:true,readFault:'older daemon'},'ws');assert.equal(await p.locator('.noview').innerText(),'Daemon of an older build: restart it');assert.equal(await p.locator('.noview .spinner').count(),0);await p.close();
 m=clone(base);Object.assign(m,{statusRead:false,stale:true,readFault:'older daemon',lastRead:'2026-10-11T06:02:00Z',online:true});p=await open(base,'ws');await p.evaluate(m=>window.cuejackUpdate(m),m);assert.equal((await p.locator('#notice').innerText()).replace(/\s+/g,' ').trim(),'Daemon of an older build: restart it Restart');await p.getByRole('button',{name:'Restart',exact:true}).click();assert.deepEqual(await last(p),{action:'service-restart'});await p.close();
 // An installed build that cannot start: why, and Restart.
 m=clone(base);m.online=true;m.setup={...m.setup,daemon:{...m.setup?.daemon,held:'Cuejack 26.1228.1-beta is installed, but it cannot start with your data, so 26.1227.1-beta goes on. To try again and see the reason: cuejack service restart'}};p=await open(m,'ws');assert.match(await p.locator('#notice').innerText(),/^Cuejack 26\.1228\.1-beta is installed/);await p.locator('#notice').getByRole('button',{name:'Restart'}).click();assert.deepEqual(await last(p),{action:'service-restart'});await shot(p,'held-upgrade');await p.close();
 // A kept worktree.
 m=clone(base);const repo=m.presentation.repositories.find(r=>r.workspaces.some(w=>w.card&&w.kind==='worktree')),w=repo.workspaces.find(w=>w.card&&w.kind==='worktree');Object.assign(w,{state:'kept',workspaceId:'ws_kept',label:'search-results',branch:'cuejack/search-results'});w.card.rows=[];w.card.needs=0;w.card.title='search-results';delete w.card.since;
 p=await open(m,'ws');const card=p.locator('[data-card]').filter({hasText:'search-results'});assert.equal(await card.locator('.kept-badge').innerText(),'kept');assert.equal(await card.locator('.live').count(),0,'the badge replaces the liveness');await at(p,'[data-card="'+(await card.getAttribute('data-card'))+'"]');await shot(p,'kept-card');
 await card.getByRole('button',{name:'search-results'}).click();assert.deepEqual(await last(p),{action:'workspace-kept',id:'ws_kept'});assert.equal(await p.locator('.kept-box .spinner').count(),1);await shot(p,'kept-reading');
 for(const [name,kept,removable,want] of [['at-risk',{files:3,strayCommits:1},true,'Work the base does not have'],['locked',{refusal:'locked'},false,'Locked with git worktree lock'],['session',{files:1,refusal:'session'},false,'A session is open in it'],['failed',null,false,'Cuejack could not read why it is kept']]){
  await p.evaluate(([m,v])=>window.cuejackUpdate({...m,kept:v}),[m,name==='failed'?{workspaceId:'ws_kept',failed:true}:{workspaceId:'ws_kept',kept,removable,...name==='session'&&{advice:'End session claude-cli-a1b2c3. If it is long gone: cuejack agent forget claude-cli-a1b2c3 --reason "..."'}}]);
  assert.equal(await p.locator('.kept-box .t').first().innerText(),want);assert.equal(await p.getByRole('button',{name:'Remove worktree…'}).count(),removable?1:0);
  if(name==='at-risk'){assert.deepEqual(await p.locator('.kept-list li').allTextContents(),['3 uncommitted files','1 commit on no branch and not in the base']);await p.getByRole('button',{name:'Remove worktree…'}).click();assert.deepEqual(await last(p),{action:'workspace-remove',id:'ws_kept'});}
  if(name==='session')assert.match(await p.locator('.kept-advice').innerText(),/^End session claude-cli-a1b2c3\. If it is long gone: cuejack agent forget/);
  await shot(p,'kept-'+name);}
 await p.getByRole('button',{name:'‹ Home'}).click();assert.deepEqual(await last(p),{action:'dismiss'});await p.close();
}
// The Tokens card and page: every state of TestTokensFixture through the real page and a bridge
// stub that answers as the controller does, with the page checks and a shot of each.
// The limits: every canvas state of TestLimitsFixture through the real page, the Limits card and its page,
// with the page checks and the time state under the pointer.
async function limitsPass(c,base,colorScheme){
 const states=JSON.parse(fs.readFileSync(path.join(path.dirname(fixture),'limits.json'),'utf8')),tokens=JSON.parse(fs.readFileSync(path.join(path.dirname(fixture),'tokens.json'),'utf8')),clone=x=>JSON.parse(JSON.stringify(x));
 const shot=async(p,name)=>{await pageChecks(p,colorScheme+'/'+name);const f=path.resolve(output,`${name}-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);};
 async function open(limits){const m=clone(base);m.limits=limits;const p=await c.newPage();await p.emulateMedia({reducedMotion:'reduce'});p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);
  await p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);window.cuejackBusy(false);},m);await p.locator('[data-tab="usage"]').click();
  await p.evaluate(([m,t])=>{const {action,seq,...asked}=calls.filter(c=>c.action==='tokens').at(-1);m.tokens={...t,seq,asked,at:'t1'};window.cuejackUpdate(m);},[m,tokens.today]);return p;}
 for(const [name,l] of Object.entries(states)){const p=await open(l);
  // The Limits card.
  assert.equal(await p.locator('[data-limits="row"]').count(),l.cards.length,name+': one row per account');
  assert.ok(await p.evaluate(()=>{const e=document.querySelector('[data-tokens="delegated"]'),q=document.querySelector('[data-limits="entry"]');return e.getBoundingClientRect().bottom<=q.getBoundingClientRect().top;}),name+': the Limits card is under the Agents card');
  for(const [i,c] of l.cards.entries())assert.ok((await p.locator('[data-limits="row"]').nth(i).innerText()).includes(c.top.line||''),name+': the row line '+c.top.line);
  // A row's status at the popover's width.
  for(const [i,c] of l.cards.entries()){if(!c.top.status)continue;const st=p.locator('[data-limits="row"]').nth(i).locator('[data-limits="status"]');
   const fit=await st.evaluate(e=>{const r=e.getBoundingClientRect(),box=e.closest('.sub').getBoundingClientRect();return {whole:e.scrollWidth<=e.clientWidth+1,inside:r.left>=box.left-1&&r.right<=box.right+1,width:document.documentElement.clientWidth};});
   assert.ok(fit.whole&&fit.inside,name+': the status "'+c.top.status+'" is clipped at '+fit.width+' px');}
  // The freshness slot of each row.
  for(const [i,c] of l.cards.entries()){const row=p.locator('[data-limits="row"]').nth(i),slot=row.locator('[data-limits="fresh"]'),st=c.fresh?.state;
   const seen=await slot.evaluate(e=>({text:[...e.childNodes].filter(n=>!n.classList?.contains('sr')).map(n=>n.textContent).join(''),icon:!!e.querySelector('svg'),color:getComputedStyle(e).color,faded:!!e.closest('.srow.stale'),title:e.title}));
   const want=st==='old'||st==='stale'?c.fresh.age:'';assert.equal(seen.text,want,name+' row '+i+': the slot');assert.equal(seen.icon,st==='stale',name+' row '+i+': the icon');assert.equal(seen.faded,st==='stale',name+' row '+i+': only stale fades');
   if(want)assert.equal(seen.title,c.fresh.tip,name+' row '+i+': the tooltip');
   assert.ok(!(await row.evaluate(e=>{const c=e.cloneNode(true);c.querySelectorAll('.sr').forEach(x=>x.remove());return c.textContent;})).includes('Stale'),name+' row '+i+': no "Stale" on the screen');}
  if(['compact','over','morning'].includes(name))await shot(p,'limits-summary-'+name);
  if(!l.cards.length){assert.equal(await p.getByText('No usage readings yet',{exact:true}).count(),1);await shot(p,'limits-'+name);await p.close();continue;}
  await p.locator('[data-limits="entry"]').click();await p.mouse.move(1,1);
  assert.equal(await p.locator('[data-limits="card"]').count(),l.cards.length,name+': one card per account');
  assert.equal(await p.locator('[data-limits="window"]').count(),l.cards.flatMap(c=>c.windows).length,name+': one line per window');
  const projections=l.cards.flatMap(c=>c.windows).filter(w=>w.to>w.fill).length;assert.equal(await p.locator('[data-limits="projection"]').count(),projections,name+': the projection segments');
  for(const w of l.cards.flatMap(c=>c.windows).filter(w=>w.note&&w.words))assert.equal(await p.getByText(w.words,{exact:true}).count()>0,true,name+': '+w.words);
  // The line under a row.
  assert.equal(await p.locator('[data-limits="window"] .reset').count(),l.cards.flatMap(c=>c.windows).filter(w=>w.note).length,name+': the reset lines');
  if(name==='over')assert.equal(await p.locator('.ghost.full').count(),1,'over: one amber segment');
  if(name==='out')assert.equal(await p.locator('.reset .pace.hot').first().innerText(),'Limit reached');
  // The card's freshness slot.
  if(name==='stale')assert.equal(await p.locator('[data-limits="card"] [data-limits="fresh"]').evaluate(e=>[...e.querySelectorAll('[aria-hidden="true"]')].map(x=>x.textContent).join('')),'42 min ago · Mac mini','R196: the stale slot');
  if(name==='old')assert.equal(await p.locator('[data-limits="card"] [data-limits="fresh"] span[aria-hidden="true"]').innerText(),'42 min ago','R196: the old slot');
  if(name==='on')assert.equal(await p.locator('[data-limits="card"] [data-limits="fresh"]').count(),0,'R196: no slot when fresh');
  assert.ok(!(await p.locator('main').evaluate(e=>{const c=e.cloneNode(true);c.querySelectorAll('.sr').forEach(x=>x.remove());return c.textContent;})).includes('Stale'),name+': no "Stale" on the cards');
  if(name==='away')assert.equal(await p.locator('[data-limits="away"]').innerText(),'MacBook Pro was slow to answer');
  if(name==='unread')assert.equal(await p.locator('[data-limits="note"]').innerText(),'1 of 5 windows unread');
  // Each provider's logo and name.
  if(name==='agy')for(const n of ['Antigravity','Claude','Codex']){const q=p.locator('[data-limits="card"]').filter({hasText:n}).first();assert.equal(await q.locator('.av svg[aria-label]').count(),1,'agy: '+n+' logo');}
  await shot(p,'limits-'+name);
  if(name==='longname'){
   // A stale card of a Mac with a 40-character CJK name in the 380 px popover.
   const long=l.cards[0].fresh.machine,q=p;assert.equal([...long].length,40);
   const fit=await q.evaluate(()=>{const card=document.querySelector('[data-limits="card"]'),slot=card.querySelector('[data-limits="fresh"]'),x=e=>{const b=e.getBoundingClientRect();return {left:b.left,right:b.right};},age=slot.querySelector('.ago');
    return {w:document.documentElement.clientWidth,icon:x(slot.querySelector('svg')),pc:x(card.querySelector('.pc')),age:age&&x(age),ageWhole:!!age&&age.scrollWidth<=age.clientWidth+1,title:slot.title,sr:slot.querySelector('.sr').textContent};});
   const inside=b=>b&&b.left>=0&&b.right<=fit.w;
   assert.ok(inside(fit.icon)&&inside(fit.age)&&fit.ageWhole,colorScheme+': the stale icon and age are not whole inside the popover: '+JSON.stringify(fit));
   assert.ok(inside(fit.pc),colorScheme+': the percentage is outside the popover: '+JSON.stringify(fit.pc));
   assert.ok(fit.title.endsWith(long)&&fit.sr.endsWith(long),'the tooltip and the accessible text keep the full name');}
  if(name==='compact'){
   // The pointer on a row.
   const row=p.locator('[data-limits="card"]').filter({hasText:'Claude'}).filter({hasNotText:'Antigravity'}).locator('[data-limits="window"]').first(),h=(await row.boundingBox()).height;
   await row.hover();assert.equal(await row.locator('.clock').evaluate(e=>getComputedStyle(e).opacity),'1');assert.equal(await row.locator('.clock').innerText(),'2h 30m');
   assert.equal(await row.locator('.used').evaluate(e=>getComputedStyle(e).opacity),'1');assert.equal((await row.boundingBox()).height,h,'R192: the row height stays');
   assert.equal(await row.getAttribute('title'),'resets Sat 18:00');await shot(p,'limits-hover');
   const argon=p.locator('[data-limits="window"][aria-label$="not started"]').first();await argon.hover();assert.equal(await argon.locator('.tsay').evaluate(e=>getComputedStyle(e).opacity),'1');
   await p.locator('.provider-name').first().hover();await shot(p,'limits-hover-name');
   await p.locator('button.tback').click();assert.equal(await p.locator('[data-limits="entry"]').count(),1,'Back returns to the Usage tab');}
  await p.close();}
 const p=await open({...states.over,failed:true});await p.locator('[data-limits="entry"]').click();await p.mouse.move(1,1);assert.match(await p.locator('[data-limits="failed"]').innerText(),/^Not read · figures of \d\d:\d\d\s*Retry$/);await shot(p,'limits-failed');
 await p.getByRole('button',{name:'Retry',exact:true}).click();assert.equal(await p.evaluate(()=>calls.at(-1).action),'tokens','Retry asks again');await p.close();
}
// The page keeps the spinner of a first read from 200 to 500 ms after the ask, so an answer that came in
// that time under load showed the spinner and not the view. With Date.now standing still each answer comes at once.
// In the page alone: Playwright's clock is the context's, which the other parts' pages share.
const stillClock=p=>p.addInitScript(()=>{const at=Date.now();Date.now=()=>at;});
async function tokensPass(c,base,colorScheme){
 const states=JSON.parse(fs.readFileSync(path.join(path.dirname(fixture),'tokens.json'),'utf8')),clone=x=>JSON.parse(JSON.stringify(x));
 const m0=clone(base);m0.here='Mac mini';m0.machines=[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}];let seq=0;
 // The view carries the number of the latest ask, as the controller's answer does.
 const give=async(p,view)=>p.evaluate(m=>{window.cuejackBusy(false);const {action,seq,...asked}=calls.filter(c=>c.action==='tokens').at(-1)||{};m.tokens.seq=seq;m.tokens.asked=asked;window.cuejackUpdate(m);},{...m0,tokens:{...view,at:'t'+(++seq)}});
 const shot=async(p,name)=>{await pageChecks(p,colorScheme+'/'+name);const f=path.resolve(output,`${name}-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);};
 const last=p=>p.evaluate(()=>{const {seq,...m}=calls.at(-1);return m;});
 async function open(view,page=true){const p=await c.newPage();await p.emulateMedia({reducedMotion:'reduce'});/* the shots are of figures at rest */await stillClock(p);p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);
  await p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);window.cuejackBusy(false);},m0);await p.locator('[data-tab="usage"]').click();
  // Opening the tab.
  assert.deepEqual(await last(p),{action:'tokens',period:'today',by:'model'});assert.equal(await p.locator('[data-tokens="entry"] .tfig').count(),0);
  await give(p,view);if(page&&view.read)await p.locator('[data-tokens="entry"]').click();return p;}
 const at=(p,sel,pad=12)=>p.evaluate(([sel,pad])=>{const m=document.getElementById('main'),n=document.querySelector(sel);m.scrollTop+=n.getBoundingClientRect().top-m.getBoundingClientRect().top-pad;},[sel,pad]);
 // The card.
 let p=await open(states.today,false);
 assert.equal(await p.locator('[data-tokens="entry"] .tfig').innerText(),'18.83M');assert.equal(await p.locator('[data-tokens="entry"] .tamt').innerText(),'$18.02');
 assert.equal(await p.getByText('7 days').count(),0,'no "7 days" caption on the card');assert.equal(await p.locator('[data-tokens="entry"] svg[role="img"] .tb').count(),7);
 assert.equal(await p.locator('[data-limits="row"]').count(),2,'the Limits card stays');
 assert.ok(await p.evaluate(()=>{const e=document.querySelector('[data-tokens="entry"]'),q=document.querySelector('[data-limits="entry"]');return e.getBoundingClientRect().bottom<=q.getBoundingClientRect().top;}),'the card is above the Limits card');
 await shot(p,'tokens-entry');
 await p.getByRole('button',{name:/^Machines: All machines/}).click();assert.deepEqual(await p.getByRole('menuitemradio').allInnerTexts().then(x=>x.map(t=>t.replace(/\s+/g,' ').trim())),['✓ All machines','Mac mini','MacBook Pro']);await shot(p,'tokens-filter');
 await p.getByRole('menuitemradio',{name:/MacBook Pro/}).click();assert.deepEqual(await last(p),{action:'tokens',period:'today',by:'model',machine:'m_mbp'});await give(p,{...states.today,selection:{period:'today',by:'model',machine:'m_mbp'}});
 assert.equal(await p.getByRole('button',{name:'Machines: MacBook Pro'}).count(),1);await p.close();
 // Today.
 p=await open(states.today);
 assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'18.83M');assert.deepEqual(await p.locator('.tkrows span:not(.pc):not(.ct)').allInnerTexts(),['Input','Output','Cache write','Cache read']);
 assert.deepEqual(await p.locator('.tkrows .ct').allInnerTexts(),['103,937','206,521','311,016','18,205,369']);
 assert.equal(await p.locator('.ttrend .tb[opacity="1"]').count(),1,'only today is in the figure');assert.equal(await p.locator('.ttrend .tb[fill="var(--brand)"]').count(),1,'today is the brand');assert.equal(await p.locator('.ttrend .tb').count(),7);
 await shot(p,'tokens-today');
 await p.locator('.ttrend .tslot').nth(3).hover();assert.match(await p.locator('.trd').innerText(),/Tue 10 Nov\s*12\.\d+M\s*\$/);await shot(p,'tokens-today-hover');await p.mouse.move(5,5);
 await p.locator('[data-tokens="figure"]').click();assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'18,826,843');await shot(p,'tokens-today-exact');await p.locator('[data-tokens="figure"]').click();
 // The groups.
 await at(p,'[aria-label="Token kinds"]');const row=p.locator('.tgitem').first().getByRole('button');assert.equal(await row.getAttribute('aria-expanded'),'false');await row.click();
 assert.equal(await p.locator('.tgitem').first().locator('.tkrows .ct').count(),4);await at(p,'[aria-label="Token kinds"]');assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['claude-opus-5-5','gpt-5.5-codex','claude-fable-5-2']);await shot(p,'tokens-groups');
 // A choice asks the controller; the figures stay until the answer.
 await p.getByRole('button',{name:'Harness',exact:true}).click();assert.deepEqual(await last(p),{action:'tokens',period:'today',by:'harness'});assert.equal(await p.locator('.tquiet .spinner').count(),0,'R166: no Reading over a view');assert.equal(await p.locator('main').getAttribute('data-stale'),'groups');
 await give(p,states.harness);assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['Claude Code','Codex']);await shot(p,'tokens-harness');
 await p.getByRole('button',{name:'Machine',exact:true}).click();await give(p,states.machine);assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['Mac mini','MacBook Pro']);await shot(p,'tokens-machine');
 await p.evaluate(()=>document.getElementById('main').scrollTop=0);
 await p.getByRole('button',{name:'7 days',exact:true}).click();assert.deepEqual(await last(p),{action:'tokens',period:'7d',by:'machine'});await give(p,states['7days']);assert.equal(await p.locator('.ttrend .tb[opacity="1"]').count(),7);assert.equal(await p.locator('.ttrend .tb[fill="var(--brand)"]').count(),1);await shot(p,'tokens-7days');
 // A hovered counted bar stays at 3:1 or more on the card, measured on the painted pixel (the hover filter is not in computed styles).
 {const bar=await p.locator('.ttrend .tb').nth(2).boundingBox();await p.mouse.move(bar.x+bar.width/2,bar.y+bar.height/2);assert.match(await p.locator('.trd').innerText(),/^Mon 9 Nov/);
  const shotPx=await p.screenshot({clip:{x:Math.round(bar.x+bar.width/2),y:Math.round(bar.y+bar.height/2),width:1,height:1}});
  // A 1x1 PNG: every row filter reads zero neighbors, so the inflated bytes after the filter byte are the pixel (the page's CSP refuses images).
  const idat=[];for(let o=8;o<shotPx.length;){const n=shotPx.readUInt32BE(o),t=shotPx.toString('latin1',o+4,o+8);if(t==='IDAT')idat.push(shotPx.subarray(o+8,o+8+n));o+=12+n;}
  const px=[...require('node:zlib').inflateSync(Buffer.concat(idat)).subarray(1,4)],bg=(await p.locator('.tcard',{has:p.locator('.ttrend')}).evaluate(n=>getComputedStyle(n).backgroundColor)).match(/[\d.]+/g).map(Number);
  const lum=c=>c.slice(0,3).map(v=>{v/=255;return v<=0.03928?v/12.92:((v+0.055)/1.055)**2.4;}).reduce((s,v,i)=>s+v*[0.2126,0.7152,0.0722][i],0),[hi,lo]=[lum(px),lum(bg)].sort((x,y)=>y-x),ratio=(hi+0.05)/(lo+0.05);
  assert.ok(ratio>=3,colorScheme+': a hovered counted bar is '+ratio.toFixed(2)+':1 on the card');await p.mouse.move(5,5);}
 await p.getByRole('button',{name:'30 days',exact:true}).click();await give(p,states['30days']);assert.equal(await p.locator('.ttrend .tb').count(),30);await shot(p,'tokens-30days');
 await p.getByRole('button',{name:'Range',exact:true}).click();assert.deepEqual(await last(p),{action:'tokens',period:'range',by:'model',from:'2026-10-31',to:'2026-11-13'});await give(p,states.range);
 assert.equal(await p.getByLabel('From',{exact:true}).inputValue(),'2026-10-24');assert.equal(await p.locator('.ttrend .tb').count(),14);await shot(p,'tokens-range');
 await p.getByLabel('To',{exact:true}).fill('2026-10-20');assert.deepEqual(await last(p),{action:'tokens',period:'range',by:'model',from:'2026-10-20',to:'2026-10-20'},'the other date follows');
 // Back, and the Usage tab itself, return to the card.
 await give(p,states.today);await p.getByRole('button',{name:'Usage',exact:true}).first().click();assert.equal(await p.locator('[data-tokens="entry"]').count(),1);await p.close();
 // Empty; a day without data.
 p=await open(states.empty);assert.equal(await p.getByText('No token records yet',{exact:true}).count(),1);assert.equal(await p.locator('.ttrend,.tkbar,[data-tokens="figure"]').count(),0);await shot(p,'tokens-empty');await p.close();
 p=await open(states.nodata);assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'0');assert.equal(await p.locator('.tcard .tamt').innerText(),'$0.00');assert.equal(await p.locator('.ttrend rect.tb').count(),2,'two days with a short rule');
 await shot(p,'tokens-nodata');await at(p,'[aria-label="Groups"]',200);assert.equal(await p.getByText('No records today',{exact:true}).count(),1);await shot(p,'tokens-nodata-groups');await p.close();
 // A price that is not known for a part.
 p=await open(states.partial);await p.mouse.move(5,5);assert.equal(await p.locator('.tbadge').innerText(),'Partial');assert.equal((await p.locator('.tcard .tnote').innerText()).replace(/\s+/g,' '),'No price for gpt-5.6-codex. 1.03M tokens have no amount.');await shot(p,'tokens-partial');
 await at(p,'[aria-label="Token kinds"]',-60);assert.equal(await p.locator('.tgamt.np').innerText(),'No price');await shot(p,'tokens-partial-groups');await p.close();
 // A machine without an answer; cut groups; a failed read.
 p=await open({...states.away,selection:{period:'today',by:'model'}},false);assert.equal(await p.locator('[data-tokens="away"]').innerText(),'MacBook Pro did not answer','the card names the machine');await shot(p,'tokens-entry-away');await p.close();
 p=await open(states.away);assert.equal(await p.locator('[data-tokens="away"]').innerText(),'MacBook Pro did not answer');await shot(p,'tokens-away');await p.close();
 p=await open(states.cut);await p.mouse.move(5,5);assert.equal(await p.locator('.ttrend .tb').count(),20,'only the known days have a bar');await at(p,'[aria-label="Token kinds"]');assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['claude-opus-5-5','gpt-5.5-codex','1 more']);await shot(p,'tokens-cut');await p.close();
 // The records without a model name.
 p=await open(states.unnamed);await at(p,'[aria-label="Token kinds"]');assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['claude-opus-5-5','gpt-5.5-codex','Unknown','1 more']);assert.equal(await p.locator('.tgname.q').count(),2);await shot(p,'tokens-unnamed');await p.close();
 // Days before the first known day.
 p=await open(states.unknown);await p.mouse.move(5,5);assert.equal(await p.locator('.ttrend .tslot').count(),7,'every day has its place');assert.equal(await p.locator('.ttrend .tb').count(),4,'only the known days have a bar');assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'60.97M');await shot(p,'tokens-unknown-days');
 await p.locator('.ttrend .tslot').first().hover();await shot(p,'tokens-unknown-days-hover');await p.close();
 // The polish, on the record set of the polish canvas: counting began on 12 Nov.
 // The preview in the first week.
 const entryMarks=async p=>{await p.locator('[data-tokens="entry"] svg[role="img"]').waitFor();return p.evaluate(()=>{const q=s=>[...document.querySelectorAll('[data-tokens="entry"] svg[role="img"] '+s)];return {tracks:q('.tt').map(n=>n.getBoundingClientRect().height),dashed:q('.tn').length,fills:q('.tb').map(n=>n.getAttribute('fill')),line:q('.tavg').length};});};
 p=await open(states.week,false);assert.deepEqual(await entryMarks(p),{tracks:[36,36,36],dashed:4,fills:['var(--brand-soft)','var(--brand-soft)','var(--brand)'],line:0});assert.equal(await p.locator('[data-tokens="entry"] .tfig').innerText(),'41.26M');await shot(p,'tokens-week-entry');await p.close();
 p=await open(states.later,false);{const m=await entryMarks(p);assert.equal(m.tracks.length,7);assert.equal(m.dashed,0);assert.equal(m.line,1);}await shot(p,'tokens-later-entry');await p.close();
 p=await open(states.fresh,false);assert.deepEqual(await entryMarks(p),{tracks:[36],dashed:6,fills:[],line:0});assert.equal(await p.locator('[data-tokens="entry"] .tfig').innerText(),'0');await shot(p,'tokens-fresh-entry');await p.close();
 // Today in the first week.
 p=await open(states.week);await p.mouse.move(5,5);assert.deepEqual(await p.locator('.ttrend .tb').evaluateAll(n=>n.map(x=>x.getAttribute('fill'))),['var(--brand-soft)','var(--brand-soft)','var(--brand)']);
 assert.equal(await p.locator('.ttrend .tstrip').count(),1);assert.equal(await p.locator('[data-tokens="since"]').innerText(),'Counted since 12 Nov');assert.equal(await p.locator('.tkey').count(),0,'no average is named in the first week');
 assert.ok(await p.evaluate(()=>{const s=document.querySelector('.ttrend .tstrip').getBoundingClientRect(),d=[...document.querySelectorAll('.ttrend .tslot')].map(n=>n.getBoundingClientRect());return s.left>=d[0].left&&s.right<=d[3].right&&s.right>d[3].left&&s.height===7;}),'the strip runs under the days that are not counted');
 assert.notEqual(await p.evaluate(()=>getComputedStyle(document.querySelector('.ttrend .tstrip')).fill),'none','the hatch pattern resolves');
 await shot(p,'tokens-week-today');await p.locator('.ttrend .tslot').first().hover();assert.equal((await p.locator('.trd').innerText()).replace(/\s+/g,' '),'Sun 8 Nov —');await shot(p,'tokens-week-today-hover');await p.mouse.move(5,5);
 // One kinds bar at 99% Cache read.
 {const bar=await p.evaluate(()=>{const b=document.querySelector('.tkbar');return {w:b.getBoundingClientRect().width,u:[...b.children].map(u=>u.getBoundingClientRect().width)};});
  assert.equal(await p.locator('.tkbar').count(),1);assert.equal(await p.locator('.tlens').count(),0);assert.equal(bar.u.length,4);assert.ok(bar.u.every(w=>w>=2-1e-3),'each segment is at least 2 px: '+bar.u);
  assert.ok(Math.abs(bar.u.reduce((a,b)=>a+b,0)+2*(bar.u.length-1)-bar.w)<.05,'the segments and their gaps are the bar: '+bar.u+' of '+bar.w);assert.ok(bar.u[3]>bar.w*.95);}
 await at(p,'[aria-label="Token kinds"]');await shot(p,'tokens-week-kinds');await p.evaluate(()=>document.getElementById('main').scrollTop=0);
 await p.getByRole('button',{name:'7 days',exact:true}).click();await give(p,states.week7);assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'2.68B');assert.equal(await p.locator('.ttrend .tb[opacity="1"]').count(),3);assert.equal(await p.locator('.ttrend .tstrip').count(),1);await shot(p,'tokens-week-7days');
 await p.getByRole('button',{name:'30 days',exact:true}).click();await give(p,states.week30);assert.equal(await p.locator('.ttrend .tslot').count(),30);assert.equal(await p.locator('.ttrend .tb').count(),3);assert.equal(await p.locator('.ttrend .tstrip').count(),1);assert.equal(await p.locator('[data-tokens="since"]').count(),1);await shot(p,'tokens-week-30days');await p.close();
 // Long values in the chart's top row: the key stays on one line, and a hover or click replaces it cleanly.
 {const v=clone(states.later);v.average='9999.9M';v.days[3]={...v.days[3],tip:'Wed 30 Sep',compact:'9.99B',amount:'$9,999.99'};v.days[4]={...v.days[4],tip:'Wed 30 Sep',compact:'12.34B',amount:'$9,999.99'};
  p=await open(v);await p.mouse.move(5,5);
  const oneLine=async where=>{const m=await p.evaluate(()=>{const row=document.querySelector('.tkrow'),rb=row.getBoundingClientRect(),tick=document.querySelector('.ttrend svg text').getBoundingClientRect(),svg=document.querySelector('.ttrend svg').getBoundingClientRect();
   const kids=[...row.querySelectorAll('.tkey,.tkey span,.tkey b,.trd,.trd span')].filter(n=>n.getClientRects().length).map(n=>{const b=n.getBoundingClientRect();return {cls:n.className||n.tagName,text:n.textContent,rects:n.getClientRects().length,h:+b.height.toFixed(1),bottom:+b.bottom.toFixed(1),right:+b.right.toFixed(1),ws:getComputedStyle(n).whiteSpace};});
   return {row:{h:+rb.height.toFixed(1),bottom:+rb.bottom.toFixed(1),right:+rb.right.toFixed(1)},svgTop:+svg.top.toFixed(1),tickTop:+tick.top.toFixed(1),kids};});
   for(const k of m.kids){assert.equal(k.rects,1,where+': wraps '+JSON.stringify(k));assert.ok(k.h<=m.row.h+1,where+': taller than row '+JSON.stringify(k));assert.ok(k.bottom<=m.tickTop&&k.bottom<=m.svgTop,where+': overlaps chart '+JSON.stringify({k,svgTop:m.svgTop,tickTop:m.tickTop}));assert.ok(k.right<=m.row.right+1,where+': overflows row '+JSON.stringify({k,rowRight:m.row.right}));assert.equal(k.ws,'nowrap',where+': white-space '+JSON.stringify(k));}};
  assert.equal(await p.locator('.tkey').isVisible(),true,'idle: key visible');
  for(const [idx,want] of [[4,'Wed 30 Sep 12.34B $9,999.99'],[3,'Wed 30 Sep 9.99B $9,999.99']]){
   await p.locator('.ttrend .tslot').nth(idx).hover();
   if(idx===4)await shot(p,'tokens-hover-long');
   assert.equal((await p.locator('.trd').innerText()).replace(/\s+/g,' '),want);
   await oneLine('tokens-hover-long hover '+idx);
   assert.equal(await p.locator('.tkey').isVisible(),false,'hover: readout takes the key place');}
  await p.mouse.move(5,5);assert.equal(await p.locator('.tkey').isVisible(),true,'leave: key returns');assert.equal(await p.locator('.trd').innerText(),'');await oneLine('tokens-hover-long idle');
  await p.locator('.ttrend .tslot').nth(3).click();assert.equal(await p.locator('.tkey').isVisible(),false,'click: readout takes the key place');await oneLine('tokens-hover-long click');
  await p.close();}
 p=await open(states.failed);assert.match(await p.locator('[data-tokens="failed"]').innerText(),/^Not read · figures of \d\d:\d\d\s*Retry$/);assert.equal(await p.locator('[data-tokens="figure"]').innerText(),'18.83M');await shot(p,'tokens-failed');
 await p.locator('[data-tokens="failed"]').getByRole('button',{name:'Retry'}).click();assert.deepEqual(await last(p),{action:'tokens',period:'today',by:'model'});await p.close();
 p=await open(states.unread,false);assert.equal(await p.locator('[data-tokens="entry"]').isDisabled(),true);assert.equal(await p.locator('[data-tokens="entry"] .tfig').count(),0,'no figure, never a zero');assert.equal(await p.locator('[data-tokens="failed"]').count(),1);await shot(p,'tokens-unread');await p.close();
}
// The Agents card and page: the states of TestTokensFixture with the delegated work, through the
// real page, with the page checks and a shot of each.
async function delegatedPass(c,base,colorScheme){
 const states=JSON.parse(fs.readFileSync(path.join(path.dirname(fixture),'tokens.json'),'utf8')),clone=x=>JSON.parse(JSON.stringify(x));
 const m0=clone(base);m0.here='Mac mini';m0.machines=[{name:'MacBook Pro',machineId:'m_mbp',reachable:true,line:'1 agent'}];let seq=0;
 const give=async(p,view)=>p.evaluate(m=>{window.cuejackBusy(false);const {action,seq,...asked}=calls.filter(c=>c.action==='tokens').at(-1)||{};m.tokens.seq=seq;m.tokens.asked=asked;window.cuejackUpdate(m);},{...m0,tokens:{...view,at:'t'+(++seq)}});
 const shot=async(p,name)=>{await pageChecks(p,colorScheme+'/'+name);const f=path.resolve(output,`${name}-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);};
 const last=p=>p.evaluate(()=>{const {seq,...m}=calls.at(-1);return m;});
 async function open(view,page=true){const p=await c.newPage();await p.emulateMedia({reducedMotion:'reduce'});/* the shots are of figures at rest */await stillClock(p);p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);
  await p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);window.cuejackBusy(false);},m0);await p.locator('[data-tab="usage"]').click();assert.equal(await p.locator('[data-tokens="delegated"]').isDisabled(),true,'the card does not open before a read');
  await give(p,view);if(page)await p.locator('[data-tokens="delegated"]').click();return p;}
 const at=(p,sel,pad=12)=>p.evaluate(([sel,pad])=>{const m=document.getElementById('main'),n=document.querySelector(sel);m.scrollTop+=n.getBoundingClientRect().top-m.getBoundingClientRect().top-pad;},[sel,pad]);
 const card='[data-tokens="delegated"]',fig='[data-tokens="delegated-figure"]',one=t=>t.replace(/\s+/g,' ').trim();
 // The second card.
 let p=await open(states['7days'],false);
 assert.equal(await p.locator(card+' .tfig').innerText(),'36');assert.equal(one(await p.locator(card+' .tval').innerText()),'');assert.ok(!(await p.locator(card).innerText()).includes('needed'),'no owner count');assert.equal(await p.locator(card+' svg[role="img"] .tt').count(),7);
 assert.ok(await p.evaluate(()=>{const t=document.querySelector('[data-tokens="entry"]').getBoundingClientRect(),d=document.querySelector('[data-tokens="delegated"]').getBoundingClientRect(),q=document.querySelector('[data-limits="entry"]').getBoundingClientRect();return t.bottom<=d.top&&d.bottom<=q.top;}),'Tokens, Agents, then Limits');
 await shot(p,'delegated-entry');
 // The page.
 await p.locator(card).click();assert.deepEqual(await p.locator('.tseg button').evaluateAll(b=>b.map(x=>[x.innerText,x.getAttribute('aria-pressed')])),[['Today','false'],['7 days','true'],['30 days','false'],['Range','false']]);
 assert.equal(await p.locator(fig).innerText(),'379');assert.equal(await p.locator('.dunit').innerText(),'tasks');assert.equal(await p.locator('[aria-label="Agents"] .label').innerText(),'AGENTS · 7 DAYS');
 // 7 days.
 assert.equal(await p.locator('.ttrend .dcell').count(),6*24+12);assert.equal(one(await p.locator('.dramp').innerText()),'Fewer More');assert.equal(await p.locator('.dnow').count(),0);
 assert.notEqual(await p.evaluate(()=>getComputedStyle(document.querySelector('.dcell')).fill),'none','the mixed color resolves');
 await shot(p,'delegated-7days');await p.locator('.dcell[data-cell="2026-11-12 10"]').hover();assert.match(one(await p.locator('.trd').innerText()),/^Thu 12 Nov · 10:00 \d+\.\d agents$/);await shot(p,'delegated-7days-hover');await p.mouse.move(5,5);
 // The outcomes and the groups.
 await at(p,'[aria-label="How the tasks ended"]');assert.deepEqual(await p.locator('.dleg button').allInnerTexts().then(x=>x.map(one)),['Succeeded','Failed','Canceled','Open']);
 {const bar=await p.evaluate(()=>{const b=document.querySelector('.dbar');return {w:b.getBoundingClientRect().width,u:[...b.children].map(u=>u.getBoundingClientRect().width)};});assert.equal(bar.u.length,4);assert.ok(bar.u.every(w=>w>=2-1e-3));assert.ok(Math.abs(bar.u.reduce((a,b)=>a+b,0)+2*(bar.u.length-1)-bar.w)<.05,'the parts and their gaps are the bar');}
 assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['claude-impl','codex-review','claude-design','Connected sessions','codex-impl']);await shot(p,'delegated-second');
 await p.locator('.dleg button',{hasText:'Failed'}).click();assert.deepEqual(await p.locator('.dleg button').allInnerTexts().then(x=>x.map(one)),['Succeeded','Failed '+states['7days'].delegation.outcomes[1].exact,'Canceled','Open']);await shot(p,'delegated-part');
 await p.locator('.dbar u[data-part="failed"]').click();assert.equal(await p.locator('.dleg b').count(),0,'a second choice clears it');
 const asked=await p.evaluate(()=>calls.length);await p.getByRole('button',{name:'Machine',exact:true}).click();assert.deepEqual(await p.locator('.tgname').allInnerTexts(),['Mac mini','MacBook Pro']);assert.equal(await p.evaluate(()=>calls.length),asked,'the grouping is in the one view: no ask');await shot(p,'delegated-machine');
 await p.evaluate(()=>document.getElementById('main').scrollTop=0);
 // Today.
 await p.getByRole('button',{name:'Today',exact:true}).click();assert.deepEqual(await last(p),{action:'tokens',period:'today',by:'model'});await give(p,states.today);
 assert.equal(await p.locator(fig).innerText(),'36');assert.equal(await p.locator('.ttrend .tslot').count(),24);assert.equal(await p.locator('.dnow').count(),1);assert.equal(await p.locator('.dramp').count(),0);
 assert.equal(await p.locator('[aria-label="Agents"] .tnote').innerText(),states.today.delegation.hours.notes[0]);await shot(p,'delegated-today');
 await p.locator('.ttrend .tslot').nth(10).hover();assert.match(one(await p.locator('.trd').innerText()),/^Fri 13 Nov · 10:00 \d+\.\d agents$/);await shot(p,'delegated-today-hover');await p.mouse.move(5,5);
 // 30 days.
 await p.getByRole('button',{name:'30 days',exact:true}).click();await give(p,states['30days']);assert.equal(await p.locator('.ttrend .dcell').count(),29*24+12);await shot(p,'delegated-30days');
 await p.getByRole('button',{name:'Range',exact:true}).click();await give(p,states.range);assert.equal(await p.locator('.ttrend .dcell').count(),14*24);await shot(p,'delegated-range');
 // Back returns to the two cards.
 await p.getByRole('button',{name:'Usage',exact:true}).first().click();assert.equal(await p.locator(card).count(),1);assert.equal(await p.locator('[data-tokens="entry"]').count(),1);await p.close();
 // The first week.
 p=await open(states['work-week'],false);assert.equal(await p.locator(card+' svg[role="img"] .tn').count(),2);await shot(p,'delegated-week-entry');
 await p.locator(card).click();assert.equal(await p.locator('.ttrend .tstrip').count(),2);assert.equal(await p.locator('[data-tokens="delegated-since"]').innerText(),'Counted since 9 Nov');await shot(p,'delegated-week-7days');
 await p.getByRole('button',{name:'Today',exact:true}).click();await give(p,states['work-week-today']);assert.equal(await p.locator('[data-tokens="delegated-since"]').count(),0,'no hatched row, no line');await shot(p,'delegated-week-today');await p.close();
 // No task today.
 p=await open(states['work-zero'],false);assert.equal(await p.locator(card+' .tfig').innerText(),'0');await shot(p,'delegated-zero-entry');
 await p.locator(card).click();assert.equal(await p.locator(fig).innerText(),'0');assert.equal(await p.locator('.dbar,.tgroups').count(),0);await shot(p,'delegated-zero');await p.close();
 // A ledger with no task: 0 on the card, one sentence on the page.
 p=await open(states['work-none'],false);assert.equal(await p.locator(card+' .tfig').innerText(),'0');assert.equal(one(await p.locator(card+' .tval').innerText()),'No tasks yet');await shot(p,'delegated-none-entry');
 await p.locator(card).click();assert.equal(await p.locator('.tnone').innerText(),'No tasks yet. A task shows here when an agent delegates it.');assert.equal(await p.locator('.ttrend,'+fig).count(),0);await shot(p,'delegated-none');await p.close();
 // A machine that did not answer: the quiet line, on the card's tab and on the page.
 p=await open({...states.away,selection:{period:'today',by:'model'}},false);assert.equal(await p.locator('[data-tokens="away"]').innerText(),'MacBook Pro did not answer');await shot(p,'delegated-entry-away');await p.close();
 p=await open(states.away);assert.equal(await p.locator('[data-tokens="away"]').innerText(),'MacBook Pro did not answer');await shot(p,'delegated-away');await p.close();
 // No selected machine answered.
 p=await open(states.noanswer,false);assert.equal(await p.locator(card+' .tfig').innerText(),'—');assert.equal(one(await p.locator(card+' .tval').innerText()),'');await shot(p,'delegated-noanswer-entry');
 await p.locator(card).click();assert.equal(await p.locator(fig).innerText(),'—');assert.equal(await p.locator('.dunit').count(),0);assert.equal(await p.locator('.ttrend,.dbar,.tgroups').count(),0);await shot(p,'delegated-noanswer');await p.close();
 // Another selection, a shot without the contrast check: the dim figures are of another selection on purpose.
 p=await open(states.today);await p.getByRole('button',{name:'7 days',exact:true}).click();assert.equal(await p.locator('main').getAttribute('data-stale'),'all');assert.equal(await p.getByText('Reading',{exact:true}).count(),0);
 assert.equal(await p.evaluate(()=>getComputedStyle(document.querySelector('.tcard')).opacity),'0.45');{const f=path.resolve(output,`delegated-stale-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);}await p.close();
 // A refresh: the figures and bars appear at their value, nothing rolls or grows.
 p=await open(states.today,false);await p.emulateMedia({reducedMotion:'no-preference'});await p.locator('[data-tab="usage"]').click();
 {const v=clone(states.today);v.today.compact='18.97M';v.today.amount='$18.16';v.spark[6].tokens=Math.round(v.spark[6].tokens*1.6);v.delegation.todayExact='41';v.delegation.spark[6].tasks=41;
  await give(p,v);assert.equal(await p.locator('[data-tokens="entry"] .tfig').textContent(),'18.97M');assert.equal(await p.locator('[data-tokens="delegated"] .tfig').textContent(),'41');
  assert.equal(await p.locator('.rd,.rv,.rxn,[data-grow]').count(),0,'no roll, no growth');assert.equal(await p.evaluate(()=>document.getAnimations().filter(a=>a.effect?.target?.closest?.('[data-tokens]')).length),0,'nothing moves on a Usage card');}
 await p.close();
 // The width of a figure: figures of 1 to 5 digits and a compact form, from a short one to a long one and back,
 // on both cards and both pages; so also from 2 digits today to 3 for 7 days.
 {const fits=async where=>{const bad=await p.evaluate(()=>{const out=[],box=r=>({l:r.left,r:r.right,t:r.top,b:r.bottom});
   for(const f of document.querySelectorAll('#main :is(.tfig,.tamt)')){const g=document.createRange();g.selectNodeContents(f);const a=box(g.getBoundingClientRect()),v=f.querySelector('.rv'),name=(f.dataset.tokens||f.className)+' '+f.textContent;
    if(v){const b=box(v.getBoundingClientRect()),t=box(v.previousElementSibling.getBoundingClientRect());if(Math.abs(b.l-t.l)>1||Math.abs(b.r-t.r)>1)out.push(name+': the layer is '+(b.r-b.l).toFixed(1)+' px wide, the figure '+(t.r-t.l).toFixed(1));a.r=Math.max(a.r,b.r);}
    for(const s of f.parentNode.children){if(s===f||!s.offsetParent)continue;const q=box(s.getBoundingClientRect());if(q.l<a.r-.5&&a.l<q.r-.5&&q.t<a.b-.5&&a.t<q.b-.5)out.push(name+' and "'+s.textContent+'" overlap');}}return out;});assert.deepEqual(bad,[],where);};
  const frames=fits;
  const forms=['7','26','943','4,096','52,310','52,917','18.83M','7'],count=x=>Number(x.replace(/\D/g,''));
  p=await open(states.today,false);await p.emulateMedia({reducedMotion:'no-preference'});await p.locator('[data-tab="usage"]').click();
  for(const x of forms){const v=clone(states.today);v.today.compact=x;v.today.amount='$'+x;if(/^[\d,]+$/.test(x))v.delegation.todayExact=x;await give(p,v);await frames('the cards, '+x);}
  await p.locator('[data-tokens="entry"]').click();
  for(const x of forms){const v=clone(states.today);v.figure.compact=x;v.figure.amount='$'+x;await give(p,v);await frames('the Tokens page, '+x);}
  await p.getByRole('button',{name:'Usage',exact:true}).first().click();await p.locator(card).click();
  for(const x of forms.filter(x=>/^[\d,]+$/.test(x))){const v=clone(states.today);v.delegation.figure={tasks:count(x),exact:x};await give(p,v);await frames('the Agents page, '+x);}
  {const v=clone(states.today);v.delegation.figure={tasks:26,exact:'26'};await give(p,v);await p.getByRole('button',{name:'7 days',exact:true}).click();const w=clone(states['7days']);w.delegation.figure={tasks:943,exact:'943'};await give(p,w);
   assert.equal(await p.locator(fig).textContent(),'943','a figure of another length shows at once');await frames('the Agents page, 26 today then 943 for 7 days');{const f=path.resolve(output,`delegated-figure-943-moved-${colorScheme}.png`);await p.screenshot({path:f});console.log(f);}}
  // At rest (reduced motion) the same figures have no layer, and the same check holds.
  await p.emulateMedia({reducedMotion:'reduce'});for(const x of ['26','943','52,310']){const v=clone(states['7days']);v.delegation.figure={tasks:count(x),exact:x};await give(p,v);assert.equal(await p.locator('.rv').count(),0);await fits('the Agents page at rest, '+x);await shot(p,'delegated-figure-'+count(x));}
  await p.close();}
 // Before a read, and a failed first read.
 p=await open(states.unread,false);assert.equal(await p.locator(card).isDisabled(),true);assert.equal(await p.locator(card+' .tfig').count(),0,'no figure, never a zero');await p.close();
}
// Persisted grants save immediately; an unsuccessful edit is never a draft
// for another field. Unsubmitted connection forms still retain their drafts.
async function verifyGrantScope(context,base,colorScheme){
 const p=await context.newPage();await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);
 let m={...base,grants:[{id:'scope',name:'ChatGPT',allMacs:true,risky:'never',used:'used now'}]};await p.evaluate(m=>window.cuejackUpdate(m),m);await p.locator('[data-tab="settings"]').click();await p.locator('[data-page="outside"]').click();let edit=p.locator('[data-disclosure="grant:scope"]');await edit.locator('summary').click();
 assert.equal(await edit.locator('summary').evaluate(n=>getComputedStyle(n).display),'flex','text-content styles must not override the disclosure row layout');
 // The chevron turns for 0.1 s on open; measure it at rest.
 await edit.locator('summary svg').evaluate(n=>Promise.all(n.getAnimations().map(a=>a.finished)));
 assert.equal(await edit.locator('summary').evaluate(n=>Math.abs(n.getBoundingClientRect().right-n.querySelector('svg').getBoundingClientRect().right)<1),true,'the chevron sits at the right edge of the row');
 const all=()=>edit.getByRole('checkbox',{name:'Use all my Macs',exact:true}),risky=()=>edit.getByRole('combobox',{name:'Risky steps',exact:true});
 await p.evaluate(()=>render());m.grants=[{...m.grants[0],allMacs:false,risky:'ask'}];await p.evaluate(m=>window.cuejackUpdate(m),m);
 assert.equal(await all().isChecked(),false,'the checkbox follows external scope tightening');assert.equal(await risky().inputValue(),'ask','the select follows external scope tightening');
 await risky().selectOption('agents');assert.deepEqual(await p.evaluate(()=>calls.at(-1)),{action:'grant-scope',id:'scope',allMacs:false,risky:'agents'});
 await p.evaluate(()=>window.cuejackError('Scope change refused'));await all().click();assert.deepEqual(await p.evaluate(()=>calls.at(-1)),{action:'grant-scope',id:'scope',allMacs:true,risky:'ask'},'a refused risky edit cannot leak into the other field');
 await p.evaluate(()=>window.cuejackError('Scope change refused'));await risky().selectOption('agents');assert.deepEqual(await p.evaluate(()=>calls.at(-1)),{action:'grant-scope',id:'scope',allMacs:false,risky:'agents'},'a refused Mac-scope edit cannot leak into the other field');
 assert.equal(await all().isChecked(),false);assert.equal(await risky().inputValue(),'ask');await edit.scrollIntoViewIfNeeded();await p.screenshot({path:path.join(output,`grant-current-${colorScheme}.png`)});await p.close();
}
// Exercise forms through real DOM events, including snapshot restoration.
async function verifyForms(context,base){
 const p=await context.newPage();await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});await p.goto(pageURL);await p.evaluate(m=>window.cuejackUpdate(m),base);
 await p.getByRole('button',{name:'+ New workspace',exact:true}).click();let add=p.getByRole('button',{name:'Add',exact:true}),input=p.locator('[data-draft="workspace:path"]');assert.equal(await add.isDisabled(),true);await input.fill('relative/path');assert.equal(await add.isDisabled(),true);await input.fill('/tmp/team ');assert.equal(await add.isEnabled(),true);await p.evaluate(m=>window.cuejackUpdate(m),base);assert.equal(await input.inputValue(),'/tmp/team ');assert.equal(await add.isEnabled(),true);await add.click();assert.equal(await p.evaluate(()=>calls.at(-1).path),'/tmp/team ','the path keeps meaningful trailing spaces');await p.getByRole('button',{name:'Cancel',exact:true}).click();
 await p.locator('section.tables').getByRole('button',{name:'New',exact:true}).click();let create=p.getByRole('button',{name:'Create',exact:true}),name=p.locator('[data-draft="table:new:name"]');assert.equal(await create.isDisabled(),true);await name.fill('   ');assert.equal(await create.isDisabled(),true);await name.fill('Review');await p.evaluate(m=>window.cuejackUpdate(m),base);assert.equal(await create.isEnabled(),true);await name.fill('');await p.evaluate(()=>{window.cuejackBusy(true);window.cuejackBusy(false)});assert.equal(await create.isDisabled(),true,'busy completion must not enable an invalid form');await p.getByRole('button',{name:'Cancel',exact:true}).click();
 await p.locator('section.tables').getByRole('button',{name:'Join',exact:true}).click();let join=p.getByRole('button',{name:'Join…',exact:true}),code=p.locator('[data-draft="table:join:code"]');assert.equal(await join.isDisabled(),true);await code.fill('plain text');assert.equal(await join.isDisabled(),true);await code.fill('cjt2.abc');assert.equal(await join.isEnabled(),true);await p.evaluate(m=>window.cuejackUpdate(m),base);assert.equal(await join.isEnabled(),true);await p.getByRole('button',{name:'Cancel',exact:true}).click();
 await p.evaluate(m=>window.cuejackUpdate(m),{...base,status:{...base.status,devices:[{id:'fresh',name:'Fresh phone'}]}});assert.equal(await p.getByText('Fresh phone paired',{exact:true}).count(),1);await p.getByRole('button',{name:'Done',exact:true}).click();await p.evaluate(m=>window.cuejackUpdate(m),{...base,status:{...base.status,devices:[{id:'fresh',name:'Fresh phone'}]}});assert.equal(await p.getByText('Fresh phone paired',{exact:true}).count(),0,'one-time confirmation stays dismissed');
 await p.locator('[data-tab="settings"]').click();await p.evaluate(m=>window.cuejackUpdate(m),{...base,mcp:{note:'Use this configuration',clients:[{client:'codex',name:'Codex',where:'config.toml',text:'[mcp_servers.cuejack]'}]}});await p.locator('[data-page="agents"]').click();assert.equal(await p.locator('[data-mcp-config]').isVisible(),false);await p.locator('[data-disclosure="connect"] summary').click();await p.locator('[data-copy="codex"]').click();assert.equal(await p.locator('[data-copy="codex"]').getAttribute('aria-label'),'Copy');await p.evaluate(()=>window.cuejackCopied(false));assert.equal(await p.getByText('Copy failed. Select and copy the configuration',{exact:true}).isVisible(),true);assert.equal(await p.locator('[data-mcp-config]').isVisible(),true);assert.equal(await p.locator('[data-copy="codex"]').getAttribute('aria-label'),'Retry Copy');assert.equal(await p.locator('#error').innerText(),'');await p.locator('[data-copy="codex"]').click();await p.evaluate(()=>window.cuejackCopied(true));assert.equal(await p.locator('[data-copy="codex"]').getAttribute('aria-label'),'Copied');
 // The account words of the limit cards are Go's (TestLimitCards).
 await p.close();
}
// Stopped rows use the same client rules on local and paired-machine groups.
async function stoppedScreens(browser,before){
 const c=await browser.newContext({viewport:{width:380,height:720},colorScheme:'dark'}),p=await c.newPage();
 await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});
 await p.goto(pageURL);
 const a=(handle,status,harness,name='')=>({handle,status,harness,name,kind:'session',label:name||{claude:'Claude',codex:'Codex'}[harness]+' session',displayState:status,folded:status==='stopped',hide:status==='stopped',dim:status==='stopped',glow:status==='stopped'?'off':'idle'});
 const stopped=a('claude-raw','stopped','claude'),live=a('codex-raw','idle','codex'),named=a('named','idle','claude','Review notes');
 const repo={path:'/repo/.git',name:'cuejack',workspaces:[{identity:'main',label:'main',kind:'local',path:'/repo',mainCheckout:true,agents:[stopped,live,named]}]};
 let m={online:true,statusRead:true,here:'Basement Mac mini',agents:2,needs:[],settings:{revision:1},settingsRead:true,status:{},presentation:{repositories:[repo],other:[],connected:[]}};
 await p.evaluate(m=>window.cuejackUpdate(m),m);
 if(before){await p.screenshot({path:path.join(output,'menubar-before-dark.png')});await c.close();return;}
 assert.deepEqual(await p.locator('.agent-name').allTextContents(),['Codex session','Review notes']);
 let fold=p.getByRole('button',{name:'1 stopped',exact:true});assert.equal(await fold.getAttribute('aria-expanded'),'false');
 await p.screenshot({path:path.join(output,'menubar-folded-dark.png')});await fold.click();
 assert.deepEqual(await p.locator('.agent-name').allTextContents(),['Codex session','Review notes','Claude session']);
 assert.equal(await p.locator('.stopped-group .agent.dim .state').innerText(),'stopped');
 await p.screenshot({path:path.join(output,'menubar-opened-dark.png')});
 await p.evaluate(m=>window.cuejackUpdate(m),m);assert.equal(await fold.getAttribute('aria-expanded'),'true','snapshot preserves the client choice');
 await p.locator('.stopped-group .agent-open').click();assert.equal(await p.getByText('claude-raw',{exact:true}).count(),1,'handle remains in detail');
 assert.equal(await p.getByRole('button',{name:'Hide',exact:true}).count(),1);await p.getByRole('button',{name:'‹ Home',exact:true}).click();await fold.click();
 // One disclosure per project.
 m.machines=[{machineId:'remote',name:'Laptop',reachable:true,tree:{repositories:[{...repo,workspaces:[{...repo.workspaces[0],agents:[a('remote-stop','stopped','codex'),a('remote-live','working','claude')]}]}],other:[],connected:[]}}];
 await p.evaluate(m=>window.cuejackUpdate(m),m);fold=p.getByRole('button',{name:'1 stopped',exact:true});assert.equal(await fold.count(),2);assert.equal(await fold.last().getAttribute('aria-expanded'),'false');await fold.last().click();
 assert.deepEqual(await p.locator('.agent-name').allTextContents(),['Codex session','Review notes','Claude session','Codex session'],'this Mac folded, the Laptop project open');
 assert.equal(await p.locator('.project').last().locator('.proj .src-name').innerText(),'Laptop');
 // Other keeps its section and folds only its stopped rows.
 m.machines=[];m.presentation.repositories=[{...repo,noDirectory:true}];m.presentation.other=[stopped,live,named].map(a=>({handle:a.handle,tag:'no directory',label:a.label}));
 await p.evaluate(m=>window.cuejackUpdate(m),m);assert.equal(await p.locator('.other .stopped-toggle').getAttribute('aria-expanded'),'false');
 assert.deepEqual(await p.locator('.other .agent-name').allTextContents(),['Codex session','Review notes']);await p.locator('.other .stopped-toggle').click();assert.equal(await p.locator('.other .agent-name').last().innerText(),'Claude session');
 // Its page: read, unavailable, and pages of history with Show older and Latest.
 Object.assign(stopped,{name:'My conversation',label:'My conversation',why:'Its session ended. It comes back when its app resumes it.'});
 m.presentation.repositories=[repo];m.presentation.other=[];const show=()=>p.evaluate(m=>window.cuejackUpdate(m),m),said=t=>p.getByText(t,{exact:true}).count(),press=name=>p.getByRole('button',{name,exact:true}),last=()=>p.evaluate(()=>calls.filter(c=>c.action==='conversation').at(-1));await show();
 if(!await p.locator('.project .stopped-group .agent').count())await p.locator('.project .stopped-toggle').click();
 const row=p.locator('.project .agent').filter({hasText:'My conversation'});assert.equal(await row.locator('.aurora.off').count(),1);assert.equal(await row.locator('.reason,.activity').count(),0,'the stopped row has no sentence');
 await row.locator('.agent-open').click();assert.equal((await last()).id,'claude-raw');assert.equal(await p.getByRole('status',{name:'Reading conversation',exact:true}).count(),1);
 m.conversation={handle:'claude-raw',tail:true,unavailable:'The transcript is not on this Mac now.',items:[]};await show();assert.equal(await said('The transcript is not on this Mac now.'),1);
 const cut='Earlier activity of this closed work was deleted on 2026-11-14.';
 m.conversation={handle:'claude-raw',kind:'session',tail:true,before:'polder',items:[{id:'activity_deleted',kind:'activity_deleted',text:cut,deletedActivity:{at:'2026-11-14T01:00:00Z',by:'period',remains:true}},{id:'1',kind:'user',text:'Earlier prompt'},{id:'2',kind:'agent',text:'Earlier answer'},{id:'3',kind:'notice',text:'[Request interrupted by user]',event:'Interrupted'}]};await show();
 assert.equal(await said('Earlier answer'),1);assert.equal(await p.locator('.history > *').first().innerText(),cut);assert.equal(await said(stopped.why),1);
 const notice=p.locator('.history-event').filter({hasText:'Interrupted'});assert.equal(await notice.getAttribute('title'),'[Request interrupted by user]');assert.equal(await p.locator('.history-message').filter({hasText:'Request interrupted'}).count(),0,'no bubble holds the marker');
 assert.equal(await press('Latest').count(),0,'Latest is absent on the tail');await press('Show older').click();assert.equal((await last()).text,'polder');
 Object.assign(m.conversation,{tail:false,items:[{id:'0',kind:'agent',text:'An older answer'}]});await show();await press('Latest').click();assert.ok(!(await last()).text);
 m.conversation.tail=true;await show();assert.equal(await press('Latest').count(),0,'Latest clears on the tail');
 await c.close();
}
// A long unbroken task title wraps inside the task button of the idle and the stopped detail.
async function taskTitleFit(browser){
 const a=(handle,status,title)=>({handle,status,harness:'claude',kind:'session',name:handle+' notes',label:handle+' notes',displayState:status,folded:status==='stopped',dim:status==='stopped',glow:status==='stopped'?'off':'idle',tasks:[{taskId:'task_'+handle,title,state:'working'}]});
 for(const colorScheme of ['dark','light'])for(const [handle,status,title] of [['idle-long','idle','x'.repeat(256)],['stopped-long','stopped','长'.repeat(256)]]){
  const c=await browser.newContext({viewport:{width:380,height:720},colorScheme}),p=await c.newPage();
  p.on('pageerror',e=>{throw e;});
  await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}}});
  await p.goto(pageURL);
  const repo={path:'/repo/.git',name:'cuejack',workspaces:[{identity:'main',label:'main',kind:'local',path:'/repo',mainCheckout:true,agents:[a(handle,status,title)]}]};
  await p.evaluate(m=>window.cuejackUpdate(m),{online:true,statusRead:true,here:'Basement Mac mini',agents:1,needs:[],settings:{revision:1},settingsRead:true,status:{},presentation:{repositories:[repo],other:[],connected:[]}});
  if(status==='stopped')await p.getByRole('button',{name:'1 stopped',exact:true}).click();
  await p.locator('.agent').filter({hasText:handle}).locator('.agent-open').click();
  const task=p.getByRole('button',{name:title,exact:true}),where=colorScheme+'/'+handle;
  const fit=await task.evaluate(e=>{const r=e.getBoundingClientRect(),card=e.closest('.card').getBoundingClientRect(),m=document.getElementById('main');return {whole:e.scrollWidth<=e.clientWidth+1,inside:r.left>=card.left-1&&r.right<=card.right+1,page:m.scrollWidth<=m.clientWidth};});
  assert.deepEqual(fit,{whole:true,inside:true,page:true},where+': the task title stays inside its button');
  await pageChecks(p,where+' detail');
  await task.click();assert.deepEqual(await p.evaluate(()=>calls.at(-1)),{action:'task',id:'task_'+handle},where+': the task action remains');
  await c.close();
 }
}
(async()=>{
 const browser=await chromium.launch({executablePath,headless:true});
 try{
  fs.mkdirSync(output,{recursive:true});
  if(process.argv[6]?.startsWith('--stopped')){await stoppedScreens(browser,process.argv[6]==='--stopped-before');return;}
  // The parts have pages of their own and run beside each other.
  await Promise.all([stoppedScreens(browser,false),taskTitleFit(browser),...['dark','light'].map(async colorScheme=>{
   const context=await browser.newContext({viewport:{width:380,height:720},colorScheme,timezoneId:'Asia/Shanghai'});
   const page=await context.newPage();
   page.on('pageerror',error=>{throw error;});
   await page.addInitScript(()=>{window.webkit={messageHandlers:{cuejack:{postMessage(){}}}};});
   await page.goto(pageURL);
   const base=JSON.parse(fs.readFileSync(fixture,'utf8'));
   await page.evaluate(m=>window.cuejackUpdate(m),base);
   for(const tab of ['ws','usage','settings']){
    await page.locator(`[data-tab="${tab}"]`).click();
    // Before a first read each card shows a spinner, 200 ms after the popover shows it.
    if(tab==='usage'){await page.evaluate(()=>window.cuejackShown(true));await page.locator('.tspin').first().waitFor({state:'visible',timeout:2000});await page.evaluate(()=>window.cuejackShown(false));}
    await page.evaluate(()=>document.getElementById('main').scrollTop=0);
    await pageChecks(page,`${colorScheme}/${tab}`);
    // The machine filter's header.
    // "N agents" and the gold needs badge; no table count.
    assert.equal(await page.locator('#counts').innerText(),'10 agents\n3');assert.equal(await page.locator('#counts .badge').getAttribute('aria-label'),'3 need you');
    if(tab==='ws'){
     // The working Aurora turns: a green-cyan light, only while the popover shows it and the
     // scroll view has it; Reduce Motion stands it still.
     {const turn=page.locator('.aurora.working').first(),st=()=>turn.evaluate(n=>{const s=getComputedStyle(n,'::before');return [s.animationName,s.animationPlayState,s.backgroundImage.startsWith('conic-gradient')];});
      const frames=()=>page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));
      // How far the light is from where the clock and its key place it, in turns (0 to .5). A sample is late by the
      // time since its frame, so the least of six frames counts: a light in the wrong place is wrong in each.
      // The limit also leaves room for the first frame of a busy Mac, which comes after the place was computed (.044 seen).
      const lag=()=>turn.evaluate(async n=>{const P=2600;let least=null;
       for(let i=0;i<6;i++){await new Promise(r=>requestAnimationFrame(r));
        const a=document.getAnimations().find(x=>x.effect?.target===n&&x.effect.pseudoElement==='::before'&&x.animationName==='aurora-turn');if(!a)return null;
        const p=a.effect.getComputedTiming().progress,want=((Date.now()+glowSeed(n.dataset.turn)[0]*P)%P)/P,d=Math.abs(p-want)%1,l=Math.min(d,1-d);least=least===null?l:Math.min(least,l);}
       return least;});
      await auroraBehind(page,`${colorScheme}/ws`,['row','connected']);
      await turn.scrollIntoViewIfNeeded();await page.evaluate(()=>window.cuejackShown(true));await frames();
      assert.deepEqual(await st(),['aurora-turn','running',true],'a shown working light turns');
      const close=async name=>{const b=await page.locator('.agent:has(.aurora.working)').first().boundingBox();await page.screenshot({path:path.resolve(output,name),clip:{x:Math.max(0,b.x-8),y:b.y-8,width:Math.min(380,b.width+16),height:b.height+16}});};await close(`aurora-working-${colorScheme}.png`);
      const out=await turn.evaluate(n=>{const m=document.getElementById('main'),top=n.getBoundingClientRect().top-m.getBoundingClientRect().top+m.scrollTop;m.scrollTop=top>m.clientHeight?0:m.scrollHeight;const r=n.getBoundingClientRect(),v=m.getBoundingClientRect();return r.bottom<v.top||r.top>v.bottom;});
      assert.ok(out,'the fixture scrolls the light away');await frames();
      assert.equal((await st())[0],'none','an away light stops');await page.waitForTimeout(1300);
      await turn.scrollIntoViewIfNeeded();await frames();assert.equal((await st())[1],'running','back in view, it turns again');
      {const l=await lag();assert.ok(l!==null&&l<.1,'back in view, it is where the clock places it: '+l);}
      await page.evaluate(m=>window.cuejackUpdate({...m,version:'turn-refresh'}),base);await frames();
      {const l=await lag();assert.ok(l!==null&&l<.1,'a refresh keeps its place: '+l);}
      await page.evaluate(()=>window.cuejackShown(false));assert.equal((await st())[1],'paused','a closed popover pauses it');
      await page.emulateMedia({reducedMotion:'reduce'});await frames();{const s=await st();assert.ok(s[0]==='none'&&s[2],'Reduce Motion stands the light still: '+s);}
      await close(`aurora-working-reduced-${colorScheme}.png`);
      await page.emulateMedia({reducedMotion:'no-preference'});
      // A failed status read keeps the old view: its working lights stand still until a good read.
      await page.evaluate(()=>window.cuejackShown(true));
      const old=()=>page.evaluate(()=>[...document.querySelectorAll('.aurora.working')].map(n=>[n.closest('.connected')?'connected':'tree',n.classList.contains('still'),getComputedStyle(n,'::before').animationName]));
      await page.evaluate(m=>window.cuejackUpdate({...m,version:'turn-stale',statusRead:false,stale:true,lastRead:m.lastRead||'2026-12-17T01:00:00Z',readFault:'slow'}),base);
      {const o=await old();assert.ok(o.some(x=>x[0]==='connected')&&o.every(x=>x[1]&&x[2]==='none'),'a stale view stands still: '+JSON.stringify(o));}
      await page.evaluate(m=>window.cuejackUpdate({...m,version:'turn-good'}),base);
      {const o=await old();assert.ok(o.length&&o.every(x=>!x[1]),'a good read clears the stale flag on every row: '+JSON.stringify(o));}
      // Only what the scroll view shows turns: the Connected light turns once it is in view; a row out of view stays stopped.
      // Each step finds the row anew: the end of the reading spinner redraws the page once here, which detaches a kept row.
      await page.evaluate(()=>document.querySelector('.connected .aurora.working').scrollIntoView({block:'center'}));
      await page.waitForFunction(()=>{const n=document.querySelector('.connected .aurora.working');return n&&!n.classList.contains('away')&&getComputedStyle(n,'::before').animationName==='aurora-turn';},null,{timeout:5000}).catch(()=>assert.fail('the Connected light in view turns again'));
      await frames();
      {const hidden=await page.evaluate(()=>{const v=document.getElementById('main').getBoundingClientRect();return [...document.querySelectorAll('.aurora.working')].filter(n=>{const r=n.getBoundingClientRect();return r.bottom<v.top||r.top>v.bottom;}).map(n=>[n.classList.contains('away'),getComputedStyle(n,'::before').animationName]);});
       assert.ok(hidden.length&&hidden.every(x=>x[0]&&x[1]==='none'),'a row out of view stays stopped: '+JSON.stringify(hidden));}
      await page.evaluate(()=>window.cuejackShown(false));await page.evaluate(()=>document.getElementById('main').scrollTop=0);}
     assert.equal(await page.getByText('0 agents',{exact:true}).count(),0);
     assert.equal(await page.getByText('cuejack-orchestrator',{exact:true}).count(),1);
     assert.equal(await page.locator('.unknown-toggle').count(),0,'observation categories no longer change placement');
     assert.equal(await page.getByText('Acceptance A',{exact:true}).count(),1,'an unverifiable session stays in its workspace');
     assert.equal(await page.getByText('idle 2d',{exact:true}).count(),1,'a long idle session is dimmed');
     assert.equal(await page.locator('.agent.dim').count(),1);
     assert.equal(await page.locator('#main > .project .av svg[aria-label="Codex"]').count(),4,'round logos are agents');assert.equal(await page.locator('#main > .project .tk[aria-label^="Codex task"]').count(),2,'a task row leads with its task card');
     assert.equal(await page.getByRole('button',{name:'Always allow',exact:true}).count(),1,'every option of the needs-you card');
     // The machine filter.
     assert.equal(await page.locator('.filter').textContent(),'All machines▾');
     assert.equal(await page.locator('.filter .dot').count(),3);
     assert.equal(await page.locator('.filter .dot.working').count(),3);
     assert.equal(await page.locator('.filter [aria-label$=" unreachable"]').count(),1,'the unreachable machine has a no-connection icon');
     // Each machine's projects.
     assert.equal(await page.locator('#main > .project .proj-name').allTextContents().then(t=>JSON.stringify(t)),JSON.stringify(['cuejack','robin-services','relay-accept','cuejack','app','site']));
     assert.equal(await page.getByText('Tree check',{exact:true}).count(),1,'a remote agent in its project');
     assert.equal(await page.locator('.agent:has-text("Tree check") .src').count(),0,'the machine is on the header, not the row');
     assert.equal(await page.locator('.agent:has-text("cuejack-orchestrator") .src').count(),0,'this Mac carries no tag');
     assert.equal(await page.locator('.agent:has-text("Tree check") .agent-open').evaluate(n=>n.tagName+' '+getComputedStyle(n).cursor),'DIV default','a remote row opens nothing');
     assert.equal(await page.locator('.project.stale .proj .src-name').innerText(),'Studio Mac Pro in the back office');
     assert.equal(await page.locator('.project.stale .proj .src').evaluate(n=>n.scrollWidth<=n.clientWidth+1&&n.getBoundingClientRect().height<18),true,'a long tag stays on one line');
     assert.deepEqual(await page.locator('.need-line .need-summary').allTextContents(),['Fix the login wants to run make test.','Docs pass asks you to sign in to the docs host.']);
     assert.equal(await page.locator('.need-line svg[aria-label="Act on it in the iOS app"]').count(),2,'a phone icon on each other Mac\'s need, no sentence');
    }
    if(tab==='usage'){
     // The Limits card of the canvas's state "over".
     assert.deepEqual((await page.locator('[data-limits="row"] .sub').allTextContents()).map(x=>x.replace(/\u00a0/g,' ')),['5h · full in 1 h 10 min','week']);
     assert.deepEqual(await page.locator('.tentry .label').allTextContents(),['Tokens','Agents','Limits'],'the labels have no Today');
     assert.equal(await page.locator('.summary').count(),0,'no summary row');
     assert.equal(await page.getByText('The tick marks',{exact:false}).count(),0,'no footnote');
    }
    if(tab==='settings'){
     const go=async id=>{if(await page.locator('[data-settings-title]').count())await page.keyboard.press('Escape');await page.locator(`[data-page="${id}"]`).click();};
     assert.equal(await page.evaluate(()=>{const m=document.getElementById('main');return m.scrollHeight<=m.clientHeight;}),true,'the first page does not scroll');
     await go('about');
     assert.equal(await page.getByRole('button',{name:'Install',exact:true}).count(),0);
     assert.equal(await page.getByRole('button',{name:'Start',exact:true}).count(),0);
     assert.equal(await page.getByRole('button',{name:'Restart',exact:true}).count(),1);
     // Macs and phones.
     await go('macs');
     assert.equal(await page.locator('[data-mac] button:not(.mac-name)').count(),0,'no sync action');
     assert.equal(await page.getByRole('button',{name:/^Rename /}).count(),base.macs.length-1,'each other name renames its Mac');
     assert.equal(await page.locator('[data-mac] .t').evaluateAll(n=>n.every(e=>e.getBoundingClientRect().height<20)),true,'names stay on one line');
     const toMacs=()=>page.evaluate(()=>{const m=document.getElementById('main'),g=document.querySelector('[data-group="macs"]');m.scrollTop=g.offsetTop-12;});
     const shot=async name=>{const file=path.resolve(output,`${name}-${colorScheme}.png`);await page.screenshot({path:file});console.log(file);};
     // The sync captions: all synced, then one Mac not synced.
     const synced=base.macs.filter(m=>m.this||m.tone==='ok'),air=base.macs.find(m=>m.name==='Air');
     for(const [name,macs,want] of [['settings-all-synced',synced,/^synced /],['settings-one-not-synced',[...synced,air],/^1 Mac not synced$/]]){
      await page.evaluate(m=>window.cuejackUpdate(m),{...base,macs,conflicts:[]});await page.evaluate(()=>document.getElementById('main').scrollTop=0);
      for(const id of ['macs']){
       const box=await page.evaluate(id=>{const l=document.querySelector(`[data-group="${id}"]`),c=l.parentNode.querySelector('.gcap'),g=l.parentNode.nextElementSibling;const [a,b,r]=[l,c,g].map(n=>n.getBoundingClientRect());return {text:c.textContent,same:Math.abs((a.top+a.bottom)/2-(b.top+b.bottom)/2)<2,right:Math.abs(b.right-r.right)<8,below:r.top>=a.bottom};},id);
       assert.ok(box.same&&box.right&&box.below,name+' '+id+' caption on the header row: '+JSON.stringify(box));
       assert.match(box.text,want);
      }
      await shot(name);
     }
     await page.evaluate(m=>window.cuejackUpdate(m),{...base,conflicts:[]});
     await toMacs();await shot('settings-my-macs');
     // The name as the rename control, by hover, focus and the keyboard.
     const nameButton=page.getByRole('button',{name:'Rename MacBook Pro',exact:true}),line=()=>nameButton.evaluate(n=>getComputedStyle(n).textDecorationColor);
     const still=await line();await nameButton.hover();assert.notEqual(await line(),still,'hover shows the name is editable');
     await page.mouse.move(0,0);await nameButton.focus();await page.keyboard.press('Enter');
     assert.equal(await page.locator('[data-mac="pair_mbp"] input').inputValue(),'MacBook Pro');
     assert.equal(await page.evaluate(()=>document.activeElement.dataset.draft),'rename:pair_mbp','the input takes the focus');
     await toMacs();await shot('settings-rename');
     await page.locator('[data-mac="pair_mbp"]').getByRole('button',{name:'Cancel',exact:true}).click();
     // The settings that sync changed, open, with 1 and 4.
     const toConflicts=()=>page.evaluate(()=>{const m=document.getElementById('main'),t=document.querySelector('.sync-toggle');m.scrollTop+=t.getBoundingClientRect().top-m.getBoundingClientRect().top-60;});
     for(const n of [1,4]){
      await page.evaluate(m=>window.cuejackUpdate(m),{...base,conflicts:base.conflicts.slice(0,n)});
      const toggle=page.locator('.sync-toggle');
      assert.equal(await toggle.getAttribute('aria-expanded'),'false');
      if(n===4){await toConflicts();await shot('settings-sync-conflicts-closed');}
      await toggle.click();assert.equal(await page.locator('[data-conflict]').count(),n);
      for(const b of await page.locator('[data-conflict] button').all()){const box=await b.boundingBox();assert.ok(box.x>=0&&box.x+box.width<=380,'a conflict link is inside the popover');}
      // Text links at the right of the setting's line: no fill, the row text's size, Use mine green, an underline on hover and focus.
      const row=page.locator('[data-conflict]').first(),mine=row.getByRole('button',{name:/^Use mine for /}),dismiss=row.getByRole('button',{name:/^Dismiss /});
      const style=l=>l.evaluate(n=>{const c=getComputedStyle(n),t=getComputedStyle(n.closest('[data-conflict]').querySelector('.t'));return {bg:c.backgroundColor,border:c.borderTopWidth,size:c.fontSize,textSize:t.fontSize,color:c.color,under:c.textDecorationColor};});
      const [ms,ds]=[await style(mine),await style(dismiss)];
      for(const s of [ms,ds]){assert.equal(s.bg,'rgba(0, 0, 0, 0)','no fill');assert.equal(s.border,'0px','no border');assert.equal(s.size,s.textSize,'the row text size');}
      assert.notEqual(ms.color,ds.color,'Use mine is the accent, Dismiss muted');
      const [nb,mb]=[await row.locator('.t').boundingBox(),await mine.boundingBox()];assert.ok(Math.abs(nb.y-mb.y)<4&&mb.x>nb.x,'the links sit right on line 1');
      await mine.hover();assert.notEqual((await style(mine)).under,ms.under,'hover underlines');await page.mouse.move(0,0);
      await dismiss.focus();assert.equal(await page.evaluate(()=>document.activeElement.getAttribute('aria-label')),await dismiss.getAttribute('aria-label'),'keyboard reachable');
      assert.ok(await page.evaluate(()=>{const m=document.getElementById('main');return m.scrollWidth<=m.clientWidth;}),'no sideways scroll');
      await toConflicts();await shot(`settings-sync-conflicts-${n}`);
      if(n===1){const info=page.getByRole('button',{name:'About sync',exact:true});await info.click();assert.equal(await info.getAttribute('aria-expanded'),'true');assert.equal(await page.getByText('Sync keeps the newest edit. Use mine sets your value again on all your Macs',{exact:true}).isVisible(),true);await toConflicts();await shot('settings-sync-info');await info.click();}
      await toggle.click();
     }
     await page.evaluate(m=>window.cuejackUpdate(m),base);await page.keyboard.press('Escape');
    }
    const file=path.resolve(output,`${tab==='ws'?'workspaces':tab}-${colorScheme}.png`);
    await page.screenshot({path:file});console.log(file);
    if(tab==='ws'){
     // The filter open: one row per machine, then All and Only this Mac.
     await page.locator('.filter').click();
     assert.deepEqual(await page.locator('.mi').evaluateAll(n=>n.map(b=>[b.dataset.machine,b.getAttribute('aria-checked')])),[['','true'],['m_mbp','true'],['m_studio','true'],['m_air','true']]);
     assert.match(await page.locator('.mi[data-machine=""]').getAttribute('aria-label'),/^This Mac: Basement Mac mini$/);
     assert.equal(await page.locator('.mi[data-machine="m_mbp"] .d').innerText(),'4 agents · updated 3 s ago');
     assert.match(await page.locator('.mi[data-machine="m_studio"] .d').innerText(),/^last seen \d\d:\d\d$/);
     assert.equal(await page.locator('.mi[data-machine="m_air"] .d').innerText(),'no view');
     assert.equal(await page.locator('.mi[data-machine="m_mbp"] .badge').innerText(),'2');
     assert.equal(await page.locator('.mi .mi-label').evaluateAll(n=>n.every(e=>e.getBoundingClientRect().height<20)),true,'names stay on one line');
     const open=path.resolve(output,`workspaces-filter-${colorScheme}.png`);
     await page.screenshot({path:open});console.log(open);
     // One remote machine: its dot and full name on the button.
     for(const id of ['','m_studio','m_air'])await page.locator(`.mi[data-machine="${id}"]`).click();
     await page.locator('.mi[data-machine="m_mbp"]').click();
     assert.equal(await page.locator('.mi[data-machine="m_mbp"]').getAttribute('aria-checked'),'true','at least one machine stays selected');
     await page.locator('.scrim').click({position:{x:200,y:600}});
     assert.equal(await page.locator('.filter .filter-label').innerText(),'MacBook Pro 16');
     assert.equal(await page.locator('#counts').innerText(),'4 agents\n3','this Mac\'s need still shows and counts');
     assert.equal(await page.getByText('cuejack-orchestrator',{exact:true}).count(),0,'this Mac is not selected');
     assert.equal(await page.getByRole('button',{name:'Always allow',exact:true}).count(),1,'this Mac\'s needs keep their actions under any selection');
     assert.equal(await page.locator('#main .project button:not(.proj)').count(),0,'remote rows open nothing');
     const remote=path.resolve(output,`workspaces-remote-${colorScheme}.png`);
     await page.screenshot({path:remote});console.log(remote);
     // An unreachable machine: muted rows, uncolored states, its name in the tag.
     await page.locator('.filter').click();await page.locator('.mi[data-machine="m_studio"]').click();await page.locator('.mi[data-machine="m_mbp"]').click();await page.locator('.scrim').click({position:{x:200,y:600}});
     assert.equal(await page.locator('.filter .filter-label').innerText(),'Studio Mac Pro in the back office');
     assert.equal(await page.locator('.filter').evaluate(n=>n.getBoundingClientRect().height),24,'a long name does not wrap the button');
     assert.deepEqual(await page.locator('.agent.stale .reason').allInnerTexts(),['render'],'without a concrete reason, only the place: no generic waiting sentence');
     assert.equal(await page.locator('.agent.stale .agent-name').evaluate(n=>getComputedStyle(n).color===getComputedStyle(document.querySelector('.project.stale .proj .src')).color),true);
     assert.equal(await page.locator('.agent.stale .aurora').evaluate(n=>getComputedStyle(n,'::before').display),'none','stale rows have no active glow');
     assert.equal(await page.locator('.project.stale .proj .src [aria-label="Machine unreachable"]').count(),1);
     const stale=path.resolve(output,`workspaces-remote-unreachable-${colorScheme}.png`);
     await page.screenshot({path:stale});console.log(stale);
     await page.locator('.filter').click();await page.getByRole('button',{name:'All',exact:true}).click();await page.locator('.scrim').click({position:{x:200,y:600}});
     assert.equal(await page.locator('.filter .filter-label').innerText(),'All machines');
    }
    if(tab==='ws'){
     // Hover, the ⋯ menu, Remove and Undo, on local and paired rows.
     await page.evaluate(m=>{m=structuredClone(m);m.machines[0].tree.connected=[{...m.presentation.connected[0],handle:'openai-remote',label:'ChatGPT'}];window.cuejackUpdate(m);},base);
     const section=page.locator('section.connected'),row=section.locator('.agent[data-connected]').first(),remote=section.locator('.agent[data-connected="openai-remote"]');
     await section.scrollIntoViewIfNeeded();
     assert.equal(await section.getByRole('button',{name:'Manage · 2',exact:true}).count(),1);
     const shown=async n=>n.evaluate(e=>{const st=getComputedStyle(e),r=e.getBoundingClientRect();return st.visibility==='visible'&&Number(st.opacity)>0&&r.width>0;});
     const remoteBefore=await remote.locator('.cright').boundingBox();
     await remote.hover();
     const remoteShot=path.resolve(output,`connected-hover-remote-${colorScheme}.png`);
     await section.screenshot({path:remoteShot});console.log(remoteShot);
     assert.equal(await remote.locator('.more').count(),0,'a paired machine row has no ⋯');
     assert.ok(await shown(remote.locator('.cright .machine')),'the paired machine label stays visible on hover');
     assert.deepEqual(await remote.locator('.cright').boundingBox(),remoteBefore,'hover does not move a paired machine row');
     await row.hover();
     const localShot=path.resolve(output,`connected-hover-local-${colorScheme}.png`);
     await section.screenshot({path:localShot});console.log(localShot);
     assert.equal(await row.locator('.more').evaluate(n=>getComputedStyle(n).opacity),'1');
     assert.ok(await shown(row.locator('.cright .machine')),'the local machine label stays visible on hover');
     const label=await row.locator('.cright .machine').boundingBox(),more=await row.locator('.more').boundingBox();
     assert.ok(label.x+label.width<=more.x+0.5,'⋯ sits beside the label, not over it');
     await row.locator('.more').click();
     const menu=row.locator('.row-menu'),button=await row.locator('.more').boundingBox(),box=await menu.boundingBox();
     assert.ok(box.y>=button.y+button.height-4,'the menu opens below the button');
     assert.deepEqual(await menu.locator('.mi').allInnerTexts(),['Remove from list','Open Manage…']);
     const menuShot=path.resolve(output,`workspaces-connected-menu-${colorScheme}.png`);
     await page.screenshot({path:menuShot});console.log(menuShot);
     const name=await row.locator('.agent-name').innerText();
     await menu.locator('[data-connected-action="remove"]').click();
     assert.equal(await section.locator('.agent.removed .activity').innerText(),name+' hidden');
     const undoShot=path.resolve(output,`workspaces-connected-undo-${colorScheme}.png`);
     await page.screenshot({path:undoShot});console.log(undoShot);
     await section.getByRole('button',{name:'Undo',exact:true}).click();
     assert.equal(await section.locator('.agent.removed').count(),0);
     await page.evaluate(()=>document.getElementById('main').scrollTop=0);
    }
   }
   // A task page with a long activity, at the end of main.
   const model=JSON.parse(fs.readFileSync(fixture,'utf8'));
   model.detail={taskId:'task_render',state:'working',title:'Render task',brief:'Check the task page.',activity:Array.from({length:60},(_,i)=>'step '+(i+1)),now:Array.from({length:40},(_,i)=>({at:'2026-10-11T15:'+String(i).padStart(2,'0')+':00Z',text:'Now line '+(i+1)}))};
   await page.locator('[data-tab="ws"]').click();await page.evaluate(m=>window.cuejackUpdate(m),model);
   assert.equal(await page.locator('.task-page .task-title').innerText(),'Render task');
   await page.getByText('Activity · last 60',{exact:true}).click();await page.getByText('step 60',{exact:false}).scrollIntoViewIfNeeded();
   const task=path.resolve(output,`task-${colorScheme}.png`);
   await page.screenshot({path:task});console.log(task);
   // After the screenshots: a wheel past main's end overscrolls the root in Chrome, which shows
   // in a screenshot until it springs back, though no scroll offset changes.
   await pageStill(page,`${colorScheme}/task`,true);
   // A retention cut's statement, alone and with lines left.
   const cutAll='The activity of this closed work was deleted on 2026-11-14: the ledger was over its limit for kept activity.';
   model.detail={taskId:'task_cut',state:'completed',title:'Closed work',brief:'Old work.',activity:[cutAll],deletedActivity:{at:'2026-11-14T01:00:00Z',by:'budget',remains:false}};
   await page.evaluate(m=>window.cuejackUpdate(m),model);
   assert.equal(await page.getByText(cutAll,{exact:true}).isVisible(),true,'the statement alone shows without a click');
   assert.equal(await page.getByText(/Activity · last/).count(),0,'the statement is no counted line');
   const cutShot=path.resolve(output,`task-activity-deleted-${colorScheme}.png`);
   await page.screenshot({path:cutShot});console.log(cutShot);
   const cutPart=cutAll.replace('The activity','Earlier activity');
   model.detail.activity=[cutPart,'tool: go test ./... (completed)','message: done'];model.detail.deletedActivity.remains=true;
   await page.evaluate(m=>window.cuejackUpdate(m),model);
   await page.getByText('Activity · last 2',{exact:true}).click();
   const cutRows=await page.locator('.task-page details pre').last();
   assert.equal((await cutRows.innerText()).startsWith(cutPart+'\ntool: go test'),true,'the statement is the first row of the lines that remain');
   assert.equal(await cutRows.evaluate(e=>e.scrollWidth<=e.clientWidth+1),true,'the statement wraps: it is read in full');
   const partShot=path.resolve(output,`task-activity-earlier-deleted-${colorScheme}.png`);
   await page.screenshot({path:partShot});console.log(partShot);
   delete model.detail;await page.evaluate(m=>window.cuejackUpdate(m),model);
   for(const tab of ['ws','usage','settings']){await page.locator(`[data-tab="${tab}"]`).click();if(tab==='settings')await page.locator('[data-page="macs"]').click();await pageStill(page,`${colorScheme}/${tab}`,tab!=='usage');}
   await Promise.all([formScreens,readsPass,settingsPass,tokensPass,delegatedPass,limitsPass,verifyForms,verifyGrantScope].map(part=>part(context,base,colorScheme)));
   await context.close();
  })]);
 }finally{await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});
