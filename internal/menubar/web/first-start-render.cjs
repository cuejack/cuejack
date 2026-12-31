// The first-start page in its states: node first-start-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS DIR, where DIR has
// popover.json of TestPopoverPresentationFixture. The real embedded page in headless Chromium at the popover's size, in
// the four dark themes and light; no daemon and no setup. The pictures are DIR/menubar-first-*.png.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),pageURL=require('./page.cjs').url;
const [pw,executablePath,dir]=process.argv.slice(2),{chromium}=require(pw),base=JSON.parse(fs.readFileSync(path.join(dir,'popover.json'),'utf8'));
const clone=x=>JSON.parse(JSON.stringify(x)),bin='/Applications/Cuejack.app/Contents/MacOS/cuejack';
const all={claude:{harness:'claude',name:'Claude Code',version:'2.1.337'},codex:{harness:'codex',name:'Codex',version:'0.180.0'},agy:{harness:'antigravity',name:'Antigravity',version:'1.5.12'},
 four:{harness:'fourth',name:'Fourth agent',version:'3.0.1'},five:{harness:'zebra',name:'Zebra agent with a long name for a row',version:'0.9.0-nightly.20261225'}};
const steps=(agents,states=[],more={})=>[{id:'adapters',title:'Download the adapters',detail:'The first time takes a minute or two'},{id:'service',title:'Start the background service',detail:'macOS may show a notice'},
 ...agents.map(a=>({id:'connect:'+a.harness,title:'Connect '+a.name,agent:a.harness})),{id:'menubar',title:'Keep Cuejack in the menu bar'}].map((s,i)=>({...s,...(states[i]?{state:states[i]}:{}),...(more[s.id]||{})}));
const start=(state,agents=[all.claude,all.codex,all.agy],more={})=>({state,agents,canStart:['Claude Code','Codex','Antigravity'],node:'24.1.0',steps:steps(agents),
 changes:[{path:'~/.claude',what:'the entry of Cuejack'},{path:'~/.codex',what:'the entry of Cuejack'},{path:'~/.codex',what:"the trust in Cuejack's hooks. This setup is your consent, so Codex should not ask. Cuejack does not change the trust in other hooks"},{path:'~/.local/share/cuejack/acp',what:'the adapters'},{path:'~/.cuejack',what:'your tasks'},{path:'~/Library/LaunchAgents/dev.cuejack.daemon.plist',what:'starts the service at login'},{path:'~/Library/LaunchAgents/dev.cuejack.menubar.plist',what:'opens Cuejack at login'}],...more});
const mcp={command:bin,note:'These clients get no push.',clients:[{client:'claude-code',name:'Claude Code',where:'.mcp.json',text:'{}'},{client:'cursor',name:'Cursor',where:'mcp.json',text:'{"mcpServers":{}}'},{client:'vscode',name:'VS Code',where:'mcp.json',text:'{}'},{client:'antigravity',name:'Antigravity CLI',where:'a terminal and run it',text:`agy mcp add cuejack -- ${bin} mcp --originator`},{client:'generic',name:'Other',where:'x',text:'{}'}]};
const off=s=>({icon:'idle',online:false,stale:true,needs:[],settings:{},setup:{},status:{repositories:[],usage:[]},serviceControls:{install:true,start:false},mcp,start:s}),
 on=s=>({...clone(base),needs:[],machines:[],mcp,start:s}),
 // The setup read's agents: the state of each integration, or of an agent without one (agy) if it can start.
 linked=(start,agents,more)=>{const m=on(start),has=id=>agents[id]!==undefined;m.setup.integrations=[['claude','Claude Code'],['codex','Codex']].filter(([id])=>has(id)).map(([harness,name])=>({harness,name,state:agents[harness],delivery:'push'}));
  m.setup.adapters={...m.setup.adapters,clis:[...['claude','codex'].filter(has).map(provider=>({provider,command:provider,attached:'X',binary:'/x'})),...['antigravity','fourth','zebra'].filter(has).map(provider=>({provider,command:provider,own:true,binary:'/x'}))]};
  m.setup.policy={...m.setup.policy,providers:Object.keys(agents).map(name=>({name,displayName:{claude:'Claude Code',codex:'Codex',antigravity:'Antigravity'}[name],unset:agents[name]==='unset'}))};more?.(m);return m;},ok='current',three={claude:ok,codex:ok,antigravity:ok};
const pane=s=>'x-apple.systempreferences:com.apple.preference.security?Privacy_'+s,asks=f=>{const m=on(start('permissions')),p=m.setup.permissions={background:{state:'allowed',pane:'x',detail:''},folders:['Desktop','Documents','Downloads'].map(name=>({name,path:'/Users/o/'+name,pane:pane(name+'Folder'),state:'not used'})),grants:[{id:'screen',state:'not allowed',pane:pane('ScreenCapture')},{id:'control',state:'not allowed',pane:pane('Accessibility')},{id:'files',state:'not allowed',pane:pane('AllFiles')}]};f?.(p);return m;};
const long='adapter upgrade: npm ci failed: exit status 1; if the network is the cause, check the network or HTTPS_PROXY, and run the command again; npm\'s own log of the run is in npm\'s log directory (npm config get logs-dir; by default ~/.npm/_logs). '+'/Users/someone/Library/Application-Support/a-very-long-path-without-a-space/'.repeat(9);
const out={claude:{provider:'claude',name:'Claude Code',command:'claude auth login'},codex:{provider:'codex',name:'Codex',command:'codex login'}};
const five=[all.claude,all.codex,all.agy,all.four,all.five],states={
 looking:off({state:'looking',detail:'codex is at its first start. macOS checks a new program, which can take a few minutes.'}),
 start:off(start('start')),'start-one':off(start('start',[all.claude])),'start-five':off(start('start',five)),
 running:off(start('running',undefined,{steps:steps([all.claude,all.codex,all.agy],['done','done','running','','done'])})),
 'running-download':off(start('running',undefined,{steps:steps([all.claude,all.codex,all.agy],['running'],{adapters:{detail:'312 MB so far'}})})),
 failed:off(start('failed',undefined,{error:'x',steps:steps([all.claude,all.codex,all.agy],['done','done','failed','done','done'],{'connect:claude':{error:'Claude Code did not answer in 30 s'}})})),
 'failed-long':off(start('failed',five,{error:'x',steps:steps(five,['failed'],{adapters:{error:long.slice(0,1000)}})})),
 'missing-node':off(start('missing',[all.codex],{node:'node and npm not found',nodeMissing:true})),'missing-agent':off(start('missing',[])),'missing-both':off(start('missing',[],{node:'node and npm not found',nodeMissing:true})),
 'missing-place':off(start('missing',undefined,{place:'Move Cuejack to the Applications folder, then open it again.'})),
 'start-signin':off(start('start',[all.claude,{...all.codex,signIn:'codex login'},all.agy])),
 'start-warning':off(start('start',[all.agy],{warning:'Your login shell did not give its settings, so an installed agent can be missing here: /bin/zsh did not finish within 10s'})),
 permissions:asks(),'permissions-some':asks(p=>{p.folders.slice(0,3).forEach(f=>f.state='allowed');p.grants[0].state='allowed';p.grants[2].state='unknown';}),
 'permissions-old':(()=>{const m=asks(p=>{p.folders.slice(0,3).forEach(f=>f.state='allowed');p.grants[0].state='allowed';});m.unread=['setup'];return m;})(),'permissions-offline':(()=>{const m=asks(p=>{p.folders.slice(0,3).forEach(f=>f.state='allowed');p.grants[0].state='allowed';});m.online=false;m.statusRead=false;m.stale=true;return m;})(),
 'permissions-unread':(()=>{const m=asks();m.setup={};return m;})(),
 ready:linked(start('ready'),three),'ready-nophone':{...linked(start('ready'),three),noPhoneApp:true},'ready-low':linked(start('ready',undefined,{remaining:['Claude Code 2.1.300 is too old for executors: run `claude update` to get 2.1.327 or later.']}),three),'ready-one':linked(start('ready'),{codex:ok}),'ready-agy':linked(start('ready'),{antigravity:ok}),'ready-five':linked(start('ready'),{...three,fourth:ok,zebra:ok}),
 'ready-signin':linked(start('ready'),three,m=>{m.setup.notSignedIn=[out.codex];}),'ready-signin-first':linked(start('ready'),three,m=>{m.setup.notSignedIn=[out.claude];}),'ready-signin-all':linked(start('ready',undefined,{remaining:['Claude Code 2.1.300 is too old for executors: run `claude update` to get 2.1.327 or later.']}),{claude:ok,codex:ok},m=>{m.setup.notSignedIn=[out.claude,out.codex];}),'ready-signin-agy':linked(start('ready'),{codex:ok,antigravity:ok},m=>{m.setup.notSignedIn=[out.codex];}),
 'ready-open':linked(start('ready'),{codex:'absent'}),'ready-unset':linked(start('ready'),{codex:ok},m=>{m.setup.policy.providers[0].unset=true;m.setup.adapters.clis=[];}),'ready-none':linked(start('ready'),{}),'ready-old':linked(start('ready',undefined,{remaining:['Codex asks']}),three,m=>{m.online=false;m.statusRead=false;m.stale=true;}),busy:off(start('busy'))};
const looks=[['graphite','dark'],['slate','dark'],['umber','dark'],['felt','dark'],['light','light']];
(async()=>{const browser=await chromium.launch({executablePath});try{await Promise.all(looks.map(async([look,colorScheme])=>{
 const c=await browser.newContext({viewport:{width:380,height:720},colorScheme,reducedMotion:'reduce'});
 async function open(m){const p=await c.newPage();p.on('pageerror',e=>{throw e;});await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});
  await p.goto(pageURL);await p.evaluate(([m,look])=>{if(look!=='light')document.documentElement.dataset.theme=look;window.cuejackUpdate(m);window.cuejackShown(true);calls.length=0;},[m,look]);return p;}
 const sent=p=>p.evaluate(()=>calls.splice(0).filter(c=>c.action!=='tokens')),press=(p,name)=>p.getByRole('button',{name,exact:true}).click(),update=(p,m)=>p.evaluate(m=>window.cuejackUpdate(m),m);
 // A transition that still runs has other sizes than the page at rest.
 const rest=p=>p.evaluate(()=>Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished)).then(()=>{}));
 const shot=async(p,name)=>{await rest(p);assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('#app *')].filter(n=>{const r=n.getBoundingClientRect();return r.width&&(r.left<0||r.right>380.5);}).map(n=>n.className||n.tagName)),[],name+': outside the popover');
  assert.deepEqual(await p.evaluate(()=>[...document.querySelectorAll('.first *')].filter(n=>n instanceof HTMLElement&&n.scrollWidth>n.clientWidth+1&&getComputedStyle(n).display!=='inline'&&n.clientWidth).map(n=>n.textContent)),[],name+': cut');
  await p.screenshot({path:path.join(dir,`menubar-first-${name}-${look}.png`)});};
 for(const [name,m] of Object.entries(states)){const p=await open(m);assert.equal(await p.locator('nav').isVisible(),false,name);assert.equal(await p.locator('h2').count(),1,name);assert.equal(await p.locator('main button.primary').count(),/^(looking|running|ready|missing-place|busy)/.test(name)?0:1,name);
  assert.equal(await p.locator('.fan>span').count(),/^permissions/.test(name)?0:({ready:3,'ready-signin':3,'ready-signin-first':3,'ready-signin-all':2,'ready-signin-agy':2,'ready-one':1,'ready-agy':1,'ready-five':5,'ready-open':0,'ready-none':0,'ready-unset':0,'ready-old':0})[name]??(m.start.agents||[]).length,name+': a card for each agent that is there');
  if(!/five|long/.test(name))assert.ok(await p.evaluate(()=>{const m=document.getElementById('main');return m.scrollHeight<=m.clientHeight;}),name+': scrolls');
  assert.ok(!/gives and takes|takes work/.test(await p.locator('main').innerText()),name);await shot(p,name);
  // Every control has an id of its own: the focus stays on it through a poll, and a press acts on it.
  const all=()=>[...document.querySelectorAll('main button,main summary,#daemon button')].filter(n=>!n.disabled),ids=await p.evaluate(all=>eval(all)().map(n=>[n.textContent,controlKey(n)]),all.toString());
  assert.ok(ids.every(x=>x[1])&&new Set(ids.map(x=>x[1])).size===ids.length,name+': '+JSON.stringify(ids));
  for(let i=0;i<ids.length;i++){await p.evaluate(([all,i])=>eval(all)()[i].focus(),[all.toString(),i]);await update(p,{...m,agents:40+i});assert.equal(await p.evaluate(()=>controlKey(document.activeElement)),ids[i][1],name+': the focus leaves '+ids[i][0]);}
  await p.close();}
 {const a=await open(states['start-signin']);assert.ok(/Not signed in[^]*codex login/.test(await a.locator('main').innerText()));assert.equal(await a.getByRole('button',{name:'Copy',exact:true}).count(),1);assert.equal(await a.locator('button.primary').isEnabled(),true);await a.close();}
 const p=await open(states.start);await p.locator('summary').click();await shot(p,'changes');await press(p,'Set up this Mac');assert.deepEqual(await sent(p),[{action:'start-run'}]);
 // The focus stays with its control through the setup's news, and goes to the title when that is gone.
 await update(p,states.running);assert.equal(await p.evaluate(()=>document.activeElement.dataset.settingsTitle),'');
 await update(p,states.failed);await press(p,'Try again');assert.deepEqual(await sent(p),[{action:'start-run'}]);
 // Left: the popover offers it under the tabs, and at the top of Settings, once in each place.
 await press(p,'Later');assert.deepEqual(await sent(p),[{action:'start-leave'}]);
 for(const [state,words,verb] of [['start','Cuejack is not set up','Set up'],['running','Setting up this Mac','Show'],['failed','The setup did not finish','Show']]){
  const m=clone(states[state]);m.start.left=true;await update(p,m);await p.locator('[data-tab=ws]').click();assert.ok((await p.locator('#notice').innerText()).includes(words));assert.ok(!(await p.locator('#app').innerText()).includes('Daemon stopped'));await shot(p,'left-'+state);
  await p.locator('[data-tab=settings]').click();assert.equal(await p.locator('#notice').innerText(),'');assert.equal(await p.locator('.tab-badge').innerText(),'1');await shot(p,'settings-'+state);
  await p.getByRole('button',{name:words+', '+verb,exact:true}).click();assert.deepEqual(await sent(p),[{action:'start-open'}]);assert.equal(await p.locator('nav').isVisible(),false);}
 // The permissions: each Allow asks for its own, the daemon's state gives the check mark, unknown gives none, and going on
 // always works. The same rows stand on Settings' Agents.
 {const a=await open(asks()),allow=i=>a.getByRole('button',{name:'Allow',exact:true}).nth(i).click(),marks=()=>a.locator('main .okmark').count();for(const i of [0,1,2,3])await allow(i);
  assert.deepEqual(await sent(a),[{action:'notifications'},...['files','screen','control'].map(text=>({action:'setup-ask',text}))]);assert.equal(await marks(),0);
  await a.evaluate(()=>window.cuejackNotify('allowed'));assert.equal(await marks(),1);await update(a,states['permissions-some']);assert.equal(await marks(),2);assert.ok(!/Folders|Mail|Messages/.test(await a.locator('main').innerText()));
  await update(a,states['permissions-old']);assert.equal(await marks(),1,'an old check mark');await update(a,states['permissions-offline']);assert.equal(await marks(),1,'an old check mark offline');
  await update(a,{...states['permissions-offline'],start:undefined,lastRead:'2026-10-11T06:02:00Z'});await a.locator('[data-tab=settings]').click();assert.equal((await a.locator('[data-page=agents]').innerText()).replace(/\s+/g,' ').trim(),'Agents Not read');await a.locator('[data-page=agents]').click();for(const d of await a.locator('main details>summary').all())await d.click();assert.equal(await marks(),0,'old check marks in Settings');assert.ok(!/\d+ allowed/.test(await a.locator('main').innerText()));assert.equal(await a.locator('.tab-badge').innerText(),'1','only the stopped daemon');await shot(a,'settings-old');
  {const m=linked(undefined,{claude:'outdated',codex:ok});m.setup.run=m.status.run='one';await update(a,m);assert.equal(await a.locator('.tab-badge').innerText(),'1');assert.equal(await marks()>0,true);
   m.status={...m.status,run:'two'};await update(a,m);assert.equal(await marks(),0,'the read of an earlier daemon');assert.equal(await a.locator('.tab-badge').count(),0,'a count of an earlier daemon');}
  await press(a,'Back to Settings');
  await update(a,asks());await press(a,'Continue without');assert.deepEqual(await sent(a),[{action:'start-continue'}]);
  const m=asks(p=>{p.folders[1]={...p.folders[1],state:'denied'};});delete m.start;await update(a,m);await a.locator('[data-tab=settings]').click();assert.equal(await a.locator('.tab-badge').count(),0);await a.locator('[data-page=agents]').click();assert.equal(await a.getByRole('button',{name:'Allow',exact:true}).count(),3);assert.ok(!/Used by *$/m.test(await a.locator('main').innerText()));
  await press(a,'Check');assert.deepEqual((await sent(a)).filter(c=>c.action==='setup-ask'),[{action:'setup-ask',text:'folders'}]);assert.ok(!/Only if/i.test(await a.locator('main').innerText()));await press(a,'Open Settings');assert.deepEqual(await sent(a),[{action:'open-pane',text:pane('DocumentsFolder')}]);await a.locator('.gnote').scrollIntoViewIfNeeded();await shot(a,'settings-grants');
  // With Full Disk Access the row Folders is not there.
  const folders=()=>a.locator('main .item .t').getByText('Folders',{exact:true}).count();assert.equal(await folders(),1);m.setup.permissions.grants[2].state='allowed';await update(a,m);assert.equal(await folders(),0);await a.close();}
 // Allow all is a walk: the dialogs first, then each grant; the next one follows by itself only when the state says allowed.
 {const a=await open(asks()),row=()=>a.locator('main .item',{hasText:'Waiting'}).locator('.t').allInnerTexts(),setup=text=>[{action:'setup-ask',text}],let_=async(what,want,name)=>{await a.evaluate(what);assert.deepEqual(await sent(a),want,name);};
  const got=(...ids)=>asks(p=>p.grants.forEach(g=>{if(ids.includes(g.id))g.state='allowed';})),
   next=async(m,want,name)=>{await update(a,m);assert.deepEqual(await sent(a),[],name+': between two actions only');await let_(()=>window.cuejackBusy(false),want,name);},
   main=()=>a.locator('main button.primary').evaluate(n=>[n.textContent,n.disabled]),stopped=async name=>{assert.deepEqual(await row(),[],name);assert.deepEqual(await main(),['Allow all',false],name);};
  const [files,screen,control]=['Full Disk Access','Screen & System Audio Recording','Accessibility'];
  await a.clock.install();await a.evaluate(()=>window.cuejackBusy(false));await sent(a);await stopped('before');assert.deepEqual(await a.locator('main .item .t').allInnerTexts(),['Notifications',files,screen,control]);
  await press(a,'Allow all');assert.deepEqual(await sent(a),[{action:'notifications'}]);assert.deepEqual(await row(),['Notifications']);assert.deepEqual(await main(),['Allow all',true]);
  await let_(()=>window.cuejackNotify('allowed'),setup('files'),'all files');await a.evaluate(()=>window.cuejackBusy(true));await next(got(),[],'no answer yet');
  await next(got('files'),setup('screen'),'the screen');assert.deepEqual(await row(),[screen]);await shot(a,'permissions-walk');
  {const m=got('files','screen');m.unread=['setup'];await next(m,[],'an old read is no answer');await next(got('files'),[],'read again');}
  // System Settings closed: the next poll can still bring the grant; then the button is there for the rest.
  await a.evaluate(()=>window.cuejackGuideGone('files'));await a.clock.runFor(9000);assert.deepEqual(await row(),[screen],'the guide of another one');
  await a.evaluate(()=>window.cuejackGuideGone('screen'));await a.clock.runFor(5000);assert.deepEqual(await row(),[screen]);await a.clock.runFor(4000);await update(a,got('files'));await stopped('closed');
  await press(a,'Allow all');assert.deepEqual(await sent(a),setup('control'),'the rest');await a.evaluate(()=>window.cuejackGuideGone('control'));await next(got('files','control'),[],'closed, and allowed');await stopped('one is left');
  await press(a,'Allow all');assert.deepEqual(await sent(a),setup('screen'),'again');await next(got('files','screen','control'),[],'the last');assert.deepEqual(await main(),['Continue',false]);assert.equal(await a.getByRole('button',{name:'Continue without'}).count(),0);assert.equal(await a.locator('main .okmark').count(),4);await shot(a,'permissions-all');
  // A refusal, an error, the closed popover and 3 minutes stop it; what was refused is not asked for again.
  const from=async m=>{await a.evaluate(()=>{walkTo();tried.clear();window.cuejackNotify('');window.cuejackBusy(false);});await update(a,m);await press(a,'Allow all');await sent(a);};
  await from(got());await let_(()=>window.cuejackNotify('denied'),[],'notifications refused');await stopped('refused');await shot(a,'permissions-refused');await press(a,'Allow all');assert.deepEqual(await sent(a),setup('files'),'after a refusal');
  await a.evaluate(()=>window.cuejackError('cannot open System Settings'));await stopped('an error');
  await update(a,got('files','screen','control'));assert.deepEqual(await main(),['Continue',false],'only what was refused is left');
  await from(got());await a.evaluate(()=>{window.cuejackShown(false);window.cuejackShown(true);});await sent(a);await stopped('the popover closed');
  await from(got());await a.clock.runFor(181000);await stopped('3 minutes');
  // Each way out ends the walk before its own message: a poll or an answer that comes first asks for nothing.
  for(const [name,action] of [['Continue without','start-continue'],['Later','start-leave'],['Quit','quit']]){await from(got());await press(a,name);assert.deepEqual(await sent(a),[{action}]);await a.evaluate(()=>window.cuejackNotify('allowed'));await next(got('files'),[],name);await stopped(name);}
  await from(got());await a.evaluate(()=>aside('macs'));await let_(()=>window.cuejackNotify('allowed'),[],'an aside page');await a.evaluate(()=>{startAside=false;render();});await stopped('an aside page');
  // A request that the page could not send does not count as asked.
  await from(got());await update(a,{...got(),online:false});await let_(()=>window.cuejackNotify('allowed'),[],'the daemon is away');await update(a,got());await press(a,'Allow all');assert.deepEqual(await sent(a),setup('files'),'not sent before');
  // A row's own Allow takes the walk there.
  await from(got());await a.getByRole('button',{name:'Allow',exact:true}).nth(1).click();assert.deepEqual(await sent(a),setup('screen'));assert.deepEqual(await row(),[screen]);await next(got('screen'),setup('files'),'on from that row');
  // Before the setup is read, the daemon's fresh answer is what counts.
  await from(states['permissions-unread']);await let_(()=>window.cuejackNotify('allowed'),setup('files'),'not read yet');
  await press(a,'Continue without');assert.deepEqual(await sent(a),[{action:'start-continue'}]);await next(states.ready,[],'left');await update(a,got());await stopped('left');await a.close();}
 // Ready: each button opens the present page or action, and Back returns. Nothing asks before a press.
 await p.locator('nav button[data-tab=ws]').evaluate(n=>n.click());await update(p,states.ready);assert.deepEqual(await sent(p),[]);
 assert.ok((await p.locator('main').innerText()).includes('Use Cuejack: let Codex review my last commit.'));
 await press(p,'Connect');assert.equal(await p.locator('h2').innerText(),'Agents');assert.equal(await p.locator('pre[data-mcp-config=cursor]').isVisible(),true);await p.getByRole('button',{name:'Back to the start'}).click();assert.match(await p.locator('h2').innerText(),/^Ready/);
 {const a=await open(states['ready-nophone']);assert.equal(await a.getByRole('button',{name:'Pair',exact:true}).count(),0);assert.ok(!/phone/i.test(await a.locator('main').innerText()));assert.equal(await a.getByRole('button',{name:'Connect',exact:true}).count(),1);await a.close();}
 await press(p,'Pair');assert.deepEqual(await sent(p),[{action:'enroll'}]);assert.equal(await p.locator('h2').innerText(),'Macs and phones');
 await p.evaluate(()=>{window.cuejackShown(false);window.cuejackShown(true);});assert.match(await p.locator('h2').innerText(),/^Ready/);await sent(p);
 await press(p,'Done');assert.deepEqual(await sent(p),[{action:'start-leave'}]);
 // Done, or a first task: the popover as it always is, with nothing to fix.
 for(const m of [{...states.ready,start:{...states.ready.start,left:true}},on(undefined)]){await update(p,m);assert.equal(await p.locator('nav').isVisible(),true);assert.equal(await p.locator('#notice').innerText(),'');assert.equal(await p.locator('.later').count(),0);}
 // Settings' Agents: Connect and Update are for the agent of their row; why it stopped is said as for every action.
 {const m=linked(undefined,{claude:'outdated',codex:'absent',antigravity:'unset'},m=>{m.setup.adapters.current='set-old';}),a=await open(m);await a.locator('[data-tab=settings]').click();await a.locator('[data-page=agents]').click();await shot(a,'settings-connect');
  assert.ok(!/ (integrate|adapter) /.test(await a.locator('main').innerText()),'no command to copy');await sent(a);
  await a.getByRole('button',{name:'Update',exact:true}).nth(0).click();await a.getByRole('button',{name:'Connect',exact:true}).nth(0).click();await a.getByRole('button',{name:'Connect',exact:true}).nth(1).click();assert.deepEqual(await sent(a),['claude','codex','antigravity'].map(id=>({action:'connect',id})));
  await a.evaluate(()=>window.cuejackError('codex is not on PATH'));await shot(a,'settings-connect-failed');await a.close();}
 // Ready names only agents that the read shows as connected; one that is not has Connect, and an old read names none.
 {const words=async name=>{const a=await open(states[name]),t=await a.locator('main').innerText();await a.close();return t;};
  assert.match(await words('ready-open'),/Codex\s+Not connected\s+Connect/);assert.ok(!/Use Cuejack: let/.test(await words('ready-open')));assert.ok(!/Use Cuejack|Codex/.test(await words('ready-old')));assert.ok(!/Use Cuejack: let/.test(await words('ready-unset')));}
 // An agent whose own CLI says that it is signed out has the offer's step here too, and gets no first task. When that is
 // every agent, the step is the first thing.
 {const read=async name=>{const a=await open(states[name]),t=await a.locator('main').innerText();await a.close();return t.replace(/\s+/g,' ').replaceAll(' Copy','');};
  const codex=await read('ready-signin'),claude=await read('ready-signin-first'),every=await read('ready-signin-all'),agy=await read('ready-signin-agy');
  assert.match(codex,/Open a new Claude Code session.*let Antigravity review.*Codex Not signed in codex login/);
  assert.match(claude,/Open a new Codex session.*let Antigravity review.*Claude Code Not signed in claude auth login/);
  assert.match(every,/^Ready\. Sign in first .*Claude Code Not signed in claude auth login Codex Not signed in codex login .*or later\./);assert.ok(!/Use Cuejack|mcp/.test(every),every);
  assert.match(agy,/^Ready\. Connect the agent you talk to Antigravity can take work now.*agy mcp add.*Codex Not signed in codex login/);
  assert.ok(!/Not signed in/.test(await read('ready')));}
 const one=await open(states['ready-one']);assert.ok((await one.locator('main').innerText()).includes('Open a new Codex session')&&(await one.locator('main').innerText()).includes('let Codex review'));
 const agy=await open(states['ready-agy']);assert.ok((await agy.locator('main').innerText()).includes('agy mcp add cuejack -- '+bin+' mcp --originator'));
 await c.close();
}));console.log('PASS: the first-start page');}finally{await browser.close();}})().catch(e=>{console.error(e);process.exit(1);});
