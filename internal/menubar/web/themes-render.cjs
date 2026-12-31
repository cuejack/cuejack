// The dark themes: node themes-render.cjs PLAYWRIGHT_CORE CHROME_HEADLESS FIXTURE_DIR. The real page in
// headless Chromium with the synthetic models of popover.json and home.json: each theme is there before a script runs,
// a theme moves nothing, and the picker works in both appearances. Shots: menubar-theme-*.png in FIXTURE_DIR.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const [pw,executablePath,dir]=process.argv.slice(2);
if(!dir)throw new Error('Expected PLAYWRIGHT_CORE CHROME_HEADLESS FIXTURE_DIR');
const {chromium}=require(pw),{html}=require('./page.cjs');
const read=f=>JSON.parse(fs.readFileSync(path.join(dir,f),'utf8'));
const themes=JSON.parse(html.match(/const themes=(\[.*\]);/)[1]),value=(id,role)=>html.match(new RegExp(`\\[data-theme="${id}"\\]\\{[^}]*--${role}:(#[0-9a-f]{6})`))[1];
const rgb=h=>`rgb(${[1,3,5].map(i=>parseInt(h.slice(i,i+2),16)).join(', ')})`;
// Every element's box: where it is, what it says, and nothing of its colour; the picker's own marks apart.
const boxes=p=>p.evaluate(()=>[...document.querySelectorAll('#app *')].filter(n=>!n.closest('.themes')).map(n=>{const r=n.getBoundingClientRect(),s=getComputedStyle(n);return [n.tagName,r.x,r.y,r.width,r.height,s.fontSize,s.fontWeight,s.borderRadius,s.borderTopWidth,s.opacity,n.childElementCount?'':n.textContent].join(' ');}));
(async()=>{
 const browser=await chromium.launch({executablePath,headless:true});
 try{
  const popover={...read('popover.json'),online:true,statusRead:true},home={...read('home.json'),online:true,statusRead:true};
  // The page as menubar.Page gives it for a kept theme.
  async function open(theme,model,tab,colorScheme,page=''){const c=await browser.newContext({viewport:{width:380,height:720},colorScheme,reducedMotion:'reduce'}),p=await c.newPage();p.on('pageerror',e=>{throw e;});
   const src=html.replace('data-theme="graphite"',`data-theme="${theme}"`);
   await p.setContent(src.replace(/<script>[\s\S]*<\/script>/,''));const first=await p.evaluate(()=>getComputedStyle(document.body).backgroundColor);
   if(colorScheme==='dark')assert.equal(first,rgb(value(theme,'bg')),theme+': the first frame is of another theme');
   await p.clock.setFixedTime(new Date(read('clock.json').now));await p.addInitScript(()=>{window.calls=[];window.webkit={messageHandlers:{cuejack:{postMessage(s){calls.push(JSON.parse(s));}}}};});
   await p.route('http://page.test/',r=>r.fulfill({contentType:'text/html',body:src}));await p.goto('http://page.test/');
   await p.evaluate(m=>{window.cuejackUpdate(m);window.cuejackShown(true);},model);await p.locator(`[data-tab="${tab}"]`).click();if(page)await p.locator(`[data-page="${page}"]`).click();return p;}
  for(const [name,model,tab] of [['home',home,'ws'],['usage',popover,'usage'],['settings',popover,'settings']]){let still;
   for(const [id] of themes){const p=await open(id,model,tab,'dark',tab==='settings'?'macs':''),now=await boxes(p);
    still??=now;assert.deepEqual(now,still,`${id}: ${name} differs from ${themes[0][0]} in more than colour`);
    await p.screenshot({path:path.join(dir,`menubar-theme-${name}-${id}.png`)});await p.context().close();}}
  // The light appearance is the same whatever the choice, but for the picker's mark.
  for(const [name,model,tab] of [['home',home,'ws'],['usage',popover,'usage']]){let shot;for(const [id] of themes){const p=await open(id,model,tab,'light'),now=(await p.screenshot()).toString('base64');shot??=now;assert.equal(now,shot,`${id} changed ${name} in light`);await p.context().close();}}
  for(const colorScheme of ['dark','light']){const p=await open('graphite',popover,'settings',colorScheme,'look'),set=p.getByRole('group',{name:'Dark theme',exact:true});
   assert.deepEqual(await set.getByRole('button').allTextContents(),themes.map(t=>t[1]));
   for(const [i,[id,label]] of [...themes.entries()].reverse()){await p.evaluate(()=>calls.length=0);const b=set.getByRole('button',{name:label,exact:true});await b.click();
    assert.deepEqual(await p.evaluate(()=>calls),[{action:'theme',text:id}]);
    assert.deepEqual(await set.getByRole('button').evaluateAll(n=>n.map(b=>b.getAttribute('aria-pressed'))),themes.map((_,k)=>String(k===i)));
    assert.equal(await b.evaluate(n=>document.activeElement===n),true,'the focus stays');
    // At once: the page in dark; in light only the choice moves. Each preview keeps its own theme.
    assert.equal(await p.evaluate(()=>getComputedStyle(document.body).backgroundColor),colorScheme==='dark'?rgb(value(id,'bg')):'rgb(242, 241, 235)');
    assert.deepEqual(await set.locator('.look').evaluateAll(n=>n.map(x=>getComputedStyle(x).backgroundColor)),themes.map(t=>rgb(value(t[0],'bg'))));
    assert.deepEqual(await set.locator('.look .working').evaluateAll(n=>n.map(x=>getComputedStyle(x).stroke)),themes.map(t=>rgb(value(t[0],'live'))));
    // A later status read keeps it.
    await p.evaluate(m=>window.cuejackUpdate(m),popover);assert.equal(await set.getByRole('button',{name:label,exact:true}).getAttribute('aria-pressed'),'true');}
   assert.equal(await p.getByText('Used when this Mac is in the dark appearance.',{exact:true}).count(),colorScheme==='light'?1:0);
   // Offline too: it is the menu bar's own.
   await p.evaluate(m=>window.cuejackUpdate({...m,online:false,statusRead:false,stale:true}),popover);assert.equal(await set.getByRole('button',{name:'Umber',exact:true}).isEnabled(),true);
   await p.evaluate(m=>window.cuejackUpdate(m),popover);const mouse=p.mouse;await mouse.move(2,2);
   await p.screenshot({path:path.join(dir,`menubar-theme-picker-${colorScheme}.png`)});await p.context().close();}
  console.log('PASS: dark themes');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
