// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.selectionStart=0;this.selectionEnd=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 get firstChild(){return this.children[0];}
 setAttribute(k,v){this[k]=v;}
 focus(){document.activeElement=this;}
 scrollIntoView(){this.scrolledIntoView=true;const m=document.getElementById('main');if(m)m.scrollTop=0;}
 setSelectionRange(a,b){this.selectionStart=a;this.selectionEnd=b;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function content(n){return n.textContent||'';}
function all(){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(root);return nodes;}
const document={activeElement:null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const messages=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>messages.push(JSON.parse(raw))}}}};
const context=vm.createContext({window,document,console,Map,Set});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);


const model=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));
window.cuejackUpdate(model);
if(process.argv[3]==='keepAwake'){
 vm.runInContext("tab='settings';render();",context);
 const main=document.getElementById('main'),sw=()=>all().find(n=>n.role==='switch'&&n['aria-label']==='Keep awake'),word=()=>sw().parentNode.children[0].children[1].textContent;
 assert.ok(sw(),main.textContent);assert.equal(sw()['aria-checked'],'true');assert.equal(word(),'On power');
 const help=()=>all().find(n=>n.dataset.info==='awake');
 assert.equal(help()['aria-expanded'],'false');help().onclick();assert.equal(help()['aria-expanded'],'true');
 assert.ok(main.textContent.includes('The display still sleeps. A closed lid without an external display still sleeps.'),'the icon opens inline help');
 assert.ok(!main.textContent.includes('cuejack admin settings --keep-awake'),'no admin command');
 model.settings={...model.settings,keepAwake:'off'};model.status.keepAwake={setting:'off',state:'off'};window.cuejackUpdate(model);
 assert.equal(sw()['aria-checked'],'false');assert.equal(word(),'Off');
 model.settings.keepAwake='onPower';model.status.keepAwake={setting:'onPower',state:'off'};window.cuejackUpdate(model);assert.equal(word(),'Turning on');
 model.status.keepAwake={setting:'onPower',state:'failed: caffeinate ended'};window.cuejackUpdate(model);
 assert.equal(word(),'Not holding · retrying');assert.ok(main.textContent.includes('Not holding: caffeinate ended'),main.textContent);
 delete model.status.keepAwake;window.cuejackUpdate(model);
 assert.equal(sw(),undefined,'no row without a keeper');
} else if(process.argv[3]==='menuBarMotion'){
 // Settings › Appearance: the menu bar icon motion, Island by default (no Panel).
 vm.runInContext("tab='settings';settingsPage='look';render();",context);
 const pick=()=>all().find(n=>n['aria-label']==='Menu bar animation');
 let s=pick();
 assert.ok(s&&s.tagName==='select','a select row');
 assert.deepEqual(s.children.map(o=>o.textContent),['Off','Strip','Island']);
 assert.equal(s.value,'island','Island when unset');
 assert.ok(!document.getElementById('main').textContent.includes('notch'),'the help is behind the (i)');all().find(n=>n.dataset.info==='motion').onclick();
 assert.ok(document.getElementById('main').textContent.includes('can hide them behind the notch'),'the help names the strip\'s cost');
 assert.ok(document.getElementById('main').textContent.includes('Island plays a short deal at the top of the screen'),'the help names the island');
 s.value='strip';s.onchange();
 assert.deepEqual(messages.at(-1),{action:'menubar-motion',text:'strip',revision:model.settings.revision});
 s.value='island';s.onchange();
 assert.deepEqual(messages.at(-1),{action:'menubar-motion',text:'island',revision:model.settings.revision});
 model.settings.menuBarMotion='off';window.cuejackUpdate(model);
 assert.equal(pick().value,'off');
} else if(process.argv[3]==='keepActivity'){
 // One choice row in Settings; the task page's line.
 vm.runInContext("tab='settings';settingsPage='tasks';render();",context);
 const pick=()=>all().find(n=>n['aria-label']==='Keep activity of closed work');
 let s=pick();
 assert.ok(s&&s.tagName==='select','a select row');
 assert.deepEqual(s.children.map(o=>o.textContent),['7 days','30 days','90 days','365 days','Forever']);
 assert.equal(s.value,'7','7 days when unset');
 assert.ok(!document.getElementById('main').textContent.includes('Older activity is deleted once a day'),'no sub-line');
 s.value='7';s.onchange();
 assert.deepEqual(messages.at(-1),{action:'keep-activity',days:7,revision:model.settings.revision});
 s.value='0';s.onchange();
 assert.deepEqual(messages.at(-1),{action:'keep-activity',days:0,revision:model.settings.revision});
 model.settings.activityRetentionDays=0;window.cuejackUpdate(model);
 assert.equal(pick().value,'0','forever');
 model.settings.activityRetentionDays=14;window.cuejackUpdate(model);
 assert.equal(pick().value,'14');assert.equal(pick().children.at(-1).textContent,'14 days','a value set elsewhere stays shown');
 model.detail={taskId:'task_1',state:'completed',title:'Old work',activity:['The activity of this closed work was deleted on 2026-11-29.'],deletedActivity:{at:'2026-11-29T00:00:00Z',by:'period',remains:false}};
 vm.runInContext("tab='ws';render();",context);
 assert.ok(document.getElementById('main').textContent.includes('ActivityThe activity of this closed work was deleted on 2026-11-29.'),document.getElementById('main').textContent);
 assert.ok(!document.getElementById('main').textContent.includes('last'),'a statement alone is no counted line and needs no click');
 model.detail.activity=['Earlier activity of this closed work was deleted on 2026-11-29.','tool: run'];model.detail.deletedActivity.remains=true;window.cuejackUpdate(model);
 const shown=document.getElementById('main').textContent;
 assert.ok(shown.includes('Activity · last 1Earlier activity of this closed work was deleted on 2026-11-29.\ntool: run'),'the statement is the first row of the lines that remain, and is not counted: '+shown);
 model.detail.activity=['tool: run'];delete model.detail.deletedActivity;window.cuejackUpdate(model);
 assert.ok(document.getElementById('main').textContent.includes('Activity · last 1tool: run'),'no cut: every line counts');
} else if(process.argv[3]==='workspace'){
 const r=model.presentation.repositories[0];
 assert.equal(r.workspaces.length,3);
 assert.ok(r.workspaces.every(w=>w.path===r.workspaces[0].path));
 for(const w of r.workspaces){
  vm.runInContext('openRoster('+JSON.stringify(r.path)+','+JSON.stringify(w)+')',context);
  assert.equal(all().find(n=>n.className==='name')?.textContent,w.label,'workspace detail uses its identity');
  const a=w.agents[0];
  vm.runInContext('openRoster('+JSON.stringify(r.path)+','+JSON.stringify(w)+','+JSON.stringify(a)+')',context);
  assert.ok(vm.runInContext('selected',context),'agent detail must stay selected');
  assert.equal(all().find(n=>n.className==='name')?.textContent,a.label);
 }
 // Stable across snapshot order changes. Removing the selected workspace
 // must clear selection, not open the remaining workspace at its path.
 model.presentation.repositories[0].workspaces.reverse();window.cuejackUpdate(model);
 assert.equal(all().find(n=>n.className==='name')?.textContent,r.workspaces[0].agents[0].label);
 model.presentation.repositories[0].workspaces.shift();window.cuejackUpdate(model);
 assert.equal(vm.runInContext('selected',context),null);
} else if(process.argv[3]==='directory'){
 // A directory workspace without tasks.
 assert.ok(!all().some(n=>n.dataset.card==='directory'),'no card without tasks');
 assert.ok(all().some(n=>n.className==='agent-name'&&n.textContent==='Directory agent'),'directory agent is visible');
 const w=model.presentation.repositories[0].workspaces.find(w=>w.identity==='directory');
 assert.equal(w.child,false,'plain directory stays flat');
 assert.equal(messages.length,1,'shaping/disclosure needs no bridge effects beyond ready');
} else if(process.argv[3]==='dormant'){
 assert.equal(model.agents,1);
 assert.equal(model.presentation.agentCount,'1 agent');
 assert.equal(model.presentation.repositories[0].workspaces[0].count,'1 agent');
 assert.ok(!all().some(n=>n.className==='unknown-toggle'),'no category fold changes placement');
 assert.ok(!root.textContent.includes('Dormant session'),'dormant without work is hidden');
 assert.ok(root.textContent.includes('Dormant with work')&&root.textContent.includes('Unreadable session'));
 assert.ok(root.textContent.includes('Claude session'));
 assert.equal(all().filter(n=>n.className==='agent').length,3);
 window.cuejackUpdate(JSON.parse(fs.readFileSync(process.argv[4],'utf8')));
 assert.equal(all().filter(n=>n.className==='agent').length,4,'resumed session returns on the next poll');
 assert.ok(root.textContent.includes('Dormant session'));
 assert.equal(all().filter(n=>n.className==='agent-name'&&n.textContent==='Dormant with work').length,1,'no duplicate after refresh');
 assert.equal(document.getElementById('counts').textContent,'2 agents');
 assert.equal(messages.length,1,'polling has no bridge effects beyond ready');
} else if(process.argv[3]==='gui-review'){
 const buttons=t=>all().filter(n=>n.tagName==='button'&&n.textContent===t),css=html.match(/<style>([\s\S]*?)<\/style>/)[1];
 // A row's Review, then the card's option.
 const plain={...model,needs:[]};window.cuejackUpdate(plain); // the row alone: no needs-you card of this approval yet
 const rowActs=()=>all().find(n=>(n.className||'').startsWith('trow')&&n.dataset.task==='task_m5').children.find(n=>n.className==='tacts');
 assert.deepEqual(rowActs().children.map(n=>n.textContent+'|'+n.className),['Review|pill quiet'],'a request the caller decides: a quiet Review');
 assert.equal(buttons('Allow').length+buttons('Deny').length+buttons('Allow once').length+buttons('Reject').length,0,'no decision on a row');
 // After a scroll down. (The stub's scrollIntoView puts the list at its top.)
 const mainNode=document.getElementById('main');mainNode.scrollTop=840;
 const sent=messages.length;rowActs().children[0].onclick();assert.equal(messages.length,sent,'Review sends nothing');
 const reviewCard=all().find(n=>n.className==='card review');assert.ok(reviewCard,'Review shows the approval card, neutral: the caller decides');assert.ok(!all().some(n=>n.className==='card need'),'no gold card for a request the caller decides');assert.ok(content(reviewCard).includes('Caller decides')&&!content(reviewCard).includes('NEEDS YOU'),'its label says who decides');
 assert.ok(reviewCard.scrolledIntoView,'the new card is brought into view');assert.equal(mainNode.scrollTop,0,'after the restore of the old offset, not before it');assert.equal(document.activeElement,reviewCard,'and focused');assert.equal(reviewCard.tabIndex,-1);
 // A card already in the list (an owner-only approval) is the one shown and focused; no second card.
 window.cuejackUpdate({...plain,needs:[{kind:'approval',id:'apr_g',taskId:'task_m5',summary:'Bash',options:[{optionId:'yes',name:'Yes',kind:'allow_once'}]}]});mainNode.scrollTop=840;document.activeElement=null;
 rowActs().children[0].onclick();const listed=all().filter(n=>n.className==='card need');assert.equal(listed.length,1);assert.ok(listed[0].scrolledIntoView);assert.equal(document.activeElement,listed[0]);assert.equal(mainNode.scrollTop,0);
 window.cuejackUpdate(plain);
 assert.deepEqual(reviewCard.children.find(n=>n.className==='actions').children.slice(0,3).map(n=>n.textContent),['Always allow make','Allow once','Reject']);
 buttons('Allow once')[0].onclick();assert.deepEqual(messages.at(-1),{action:'approve',id:'apr_g',option:'yes'},'the card option asks Go of that option');
 assert.deepEqual(rowActs().children.map(n=>n.textContent),['Review'],'the row still offers only Review');
 const gone={...plain,presentation:{...plain.presentation,repositories:JSON.parse(JSON.stringify(plain.presentation.repositories))}};
 for(const r of gone.presentation.repositories)for(const w of r.workspaces||[])for(const x of w.card?.rows||[])delete x.need;
 window.cuejackUpdate(gone);assert.ok(!all().some(n=>n.className==='card need'),'the card leaves with its approval');window.cuejackUpdate(plain);assert.ok(!all().some(n=>n.className==='card need'),'and does not come back by itself');
 // The needs-you card: the one-time options take the words, any other keeps its harness's name.
 window.cuejackUpdate({...model,needs:[{kind:'approval',id:'apr_g',taskId:'task_m5',summary:'Bash',options:[{optionId:'always',name:'Always allow make',kind:'allow_always'},{optionId:'yes',name:'Yes',kind:'allow_once'},{optionId:'no',name:'No',kind:'reject_once'}]}]});
 const card=all().find(n=>n.className==='card need');assert.deepEqual(card.children.find(n=>n.className==='actions').children.slice(0,3).map(n=>n.textContent),['Always allow make','Allow once','Reject']);
 // Always allow listed first still is not the primary: the one fill goes to Allow once, by its kind.
 assert.deepEqual(all().filter(n=>n.tagName==='button'&&/\bprimary\b/.test(n.className||'')).map(n=>n.textContent),['Allow once'],'one primary, Allow once');
 // The fail token of NOGO and a failed outcome (rose, with a cross).
 assert.match(css,/\.chip\.nogo\{color:var\(--text2\)\}\.chip\.nogo svg\{color:var\(--fail\)\}/);
 assert.ok(!/d99a88/i.test(html),'no hard-coded NOGO color');assert.match(html,/failed:'var\(--fail\)'/,'a failed outcome is the fail color');
 assert.match(css,/#error\{color:var\(--fail\);/,'the error line is the fail color, not the needs gold');
 window.cuejackError('Daemon refused');{const e=document.getElementById('error');assert.equal(e.children[0].tagName,'svg','the error line leads with a cross');assert.equal(content(e),'Daemon refused');window.cuejackError('');assert.equal(e.children.length,0);
  // A failed copy of a control other than an MCP configuration says so on the same line, with the cross.
  vm.runInContext("copying='version';",context);window.cuejackCopied(false);assert.equal(e.children[0]?.tagName,'svg','a failed copy leads with the cross');assert.equal(content(e),'Copy failed; select the text and copy it');window.cuejackError('');}
 // The task page's stop.
 window.cuejackUpdate({...model,statusRead:true,detail:{taskId:'task_m5',title:'Promote',state:'working',rawState:'working',generation:1,card:{face:'working',state:'live',harness:'claude',urgency:11,label:'Claude Code task, working'},link:{face:'working',state:'live'}}});
 assert.ok(all().some(n=>n.className==='chip nogo'&&n.textContent==='NOGO'),'the NOGO chip of the chain');assert.ok(all().some(n=>n.dataset.face==='nogo'),'the NOGO card');
 assert.equal(buttons('Stop task').length,1);assert.equal(buttons('Stop').length,0);buttons('Stop task')[0].onclick();assert.deepEqual(messages.at(-1),{action:'task-stop',id:'task_m5',generation:1});
 // The Lobby with no session and with one.
 window.cuejackUpdate(model);const lobbySection=()=>all().find(n=>n.tagName==='section'&&n['aria-label']==='Lobby');
 assert.ok(!lobbySection(),'an empty Lobby draws nothing');assert.ok(!all().some(n=>n.textContent==='LOBBY'));
 window.cuejackUpdate(JSON.parse(fs.readFileSync(process.argv[4],'utf8')));assert.equal(lobbySection().children[0].textContent,'LOBBY');assert.ok(lobbySection().children.length>1,'the Lobby row');
} else if(process.argv[3]==='need'){
 const card=all().find(n=>n.className==='card need');
 assert.ok(card,'the approval is a need');
 assert.ok(card.children.some(n=>n.tagName==='code'&&n.textContent==='command: go test ./acme/...'),content(card));
} else if(process.argv[3]==='relay-key'){
 const card=all().find(n=>n.className==='card need'&&content(n).includes('asks to use the relay'));
 assert.ok(card,'a waiting relay key is a need');
 assert.ok(content(card).includes('Device phone asks to use the relay with a new key')&&content(card).includes('Key 0123456789abcdef'),content(card));
 card.children.find(n=>n.className==='actions').children.find(n=>n.textContent==='Confirm key').onclick();
 assert.deepEqual(messages.at(-1),{action:'relay-key',id:'rk_1',key:'ab'.repeat(32)});
} else if(process.argv[3]==='connections'){
 // The request card.
 const card=all().find(n=>n.className==='card need connection-form'&&content(n).includes('wants to use Cuejack'));
 assert.ok(card,'a waiting connection is a need');
 for(const s of ['Needs you · new connection','ChatGPT wants to use Cuejack','Code K7Q-49M','Use all my Macs (off: only mini)','Its executors ask; the agent answers. No mode that skips approvals.'])assert.ok(content(card).includes(s),s+': '+content(card));
 assert.ok(all().some(n=>n.tagName==='button'&&n['aria-label']==='What it can do'),'the capability help has an icon button');
 assert.ok(!card.children.some(n=>n.children.some(c=>c.className?.startsWith('status-badge'))),'the new connection does not repeat its controls in badges');
 const buttons=card.children.find(n=>n.className==='actions').children;
 buttons.find(n=>n.textContent==='Approve').onclick();
 assert.deepEqual(messages.at(-1),{action:'connection-decide',id:'K7Q-49M',value:true,allMacs:true,risky:'agents'});
 const box=all().find(n=>n.dataset.draft==='connection:K7Q-49M:all'),select=all().find(n=>n.dataset.draft==='connection:K7Q-49M:risky');
 box.checked=false;select.value='never';select.onchange();
 window.cuejackUpdate(model);
 const again=all().find(n=>n.dataset.draft==='connection:K7Q-49M:all');
 assert.ok(!again.checked,'the scope choice survives a poll');
 assert.ok(all().some(n=>n.textContent==='Its executors may skip approvals.'),'the level line follows the choice');
 all().find(n=>n.tagName==='button'&&n.textContent==='Approve').onclick();
 assert.deepEqual(messages.at(-1),{action:'connection-decide',id:'K7Q-49M',value:true,allMacs:false,risky:'never'});
 all().find(n=>n.tagName==='button'&&n.textContent==='Deny').onclick();
 assert.deepEqual(messages.at(-1),{action:'connection-decide',id:'K7Q-49M',value:false});
 // Settings › Connected agents.
 vm.runInContext("tab='settings';settingsPage='outside';render()",context);
 assert.ok(all().some(n=>n.dataset.settingsTitle!==undefined&&n.textContent==='Outside agents'),'the page shows');
 assert.ok(all().some(n=>n.textContent==='Not used'),'the scope line shows');
 assert.ok(all().filter(n=>n.tagName==='button'&&n.textContent==='Revoke…').every(n=>n.className==='danger'),'Revoke is a danger outline');
 all().find(n=>n.tagName==='button'&&n.textContent==='Revoke…').onclick();
 assert.deepEqual(messages.at(-1),{action:'grant-revoke',id:'grt_1'});
 const grantControl=label=>all().find(n=>n['aria-label']===label&&n.tagName!=='button');
 const scope=grantControl('Risky steps');
 scope.value='agents';scope.onchange();
 assert.deepEqual(messages.at(-1),{action:'grant-scope',id:'grt_1',allMacs:false,risky:'agents'});
 // A newer grant snapshot supersedes values that were shown before it.
 model.grants[0]={...model.grants[0],allMacs:true,risky:'never'};window.cuejackUpdate(model);
 vm.runInContext('render()',context);
 model.grants[0]={...model.grants[0],allMacs:false,risky:'ask'};window.cuejackUpdate(model);
 assert.equal(grantControl('Use all my Macs').checked,false,'external tightening updates the checkbox');
 assert.equal(grantControl('Risky steps').value,'ask','external tightening updates the select');
 grantControl('Risky steps').value='agents';grantControl('Risky steps').onchange();
 assert.deepEqual(messages.at(-1),{action:'grant-scope',id:'grt_1',allMacs:false,risky:'agents'},'editing only risky cannot broaden the tightened Mac scope');
 // A refused immediate save is not an unsubmitted draft. The next edit
 // combines its changed field with the still-persisted counterpart.
 window.cuejackError('Scope change refused');
 assert.equal(grantControl('Risky steps').value,'ask','an unconfirmed value does not replace the persisted scope');
 grantControl('Use all my Macs').checked=true;grantControl('Use all my Macs').onchange();
 assert.deepEqual(messages.at(-1),{action:'grant-scope',id:'grt_1',allMacs:true,risky:'ask'},'a refused risky change does not leak into the checkbox write');
 window.cuejackError('Scope change refused');
 grantControl('Risky steps').value='agents';grantControl('Risky steps').onchange();
 assert.deepEqual(messages.at(-1),{action:'grant-scope',id:'grt_1',allMacs:false,risky:'agents'},'a refused checkbox change does not leak into the risky write');
 assert.ok(!all().some(n=>n.dataset.draft?.startsWith('grant:')),'persisted scope controls are not drafts');
 assert.ok(all().some(n=>n.tagName==='pre'&&n.textContent==='https://relay.example/m/abc/mcp'),'the connector URL shows');
 assert.ok(all().some(n=>n.textContent==='Paste this URL into ChatGPT or another agent as a connector'));
 all().find(n=>n.tagName==='button'&&n.textContent==='Copy').onclick();
 assert.deepEqual(messages.at(-1),{action:'copy',text:'https://relay.example/m/abc/mcp'});
 window.cuejackUpdate({...model,grants:[],status:{...model.status,cloudURL:''}});
 assert.ok(!all().some(n=>n.dataset.cloudUrl!==undefined),'a closed Mac offers no connector URL');
 assert.ok(all().some(n=>n.textContent==='No connected agents'));
 // The reach switch.
 const sw=()=>all().find(n=>n['aria-label']==='Open to agents outside this Mac'&&n.tagName==='button');
 assert.ok(all().some(n=>n.textContent==='Agents such as ChatGPT connect through the relay. Its operator can technically read this; your own relay avoids it.'),'the switch says who can read the traffic');
 sw().onclick();
 assert.equal(messages.at(-1).action,'open-to-agents');assert.equal(messages.at(-1).value,true);
 window.cuejackUpdate({...model,grants:[],settings:{...model.settings,cloudIngress:true},status:{...model.status,cloudURL:''}});
 assert.ok(all().some(n=>n.textContent==="On; it opens when the daemon restarts. The relay's operator can technically read this; your own relay avoids it."),'the pending switch says so');
 window.cuejackUpdate({...model,grants:[],settings:{...model.settings,cloudIngress:false},status:{...model.status,cloudURL:'https://relay.example/m/abc/mcp'}});
 assert.ok(all().some(n=>n.textContent==="Off; it closes when the daemon restarts. The relay's operator can technically read this; your own relay avoids it."),'off, and still open until the restart');
} else if(process.argv[3]==='ask-chain'){
 const page=id=>{window.cuejackUpdate({...model,detail:{taskId:id,title:'Re-review',state:'queued',link:{face:'queued',state:'rest'}}});return all().filter(n=>n.className==='rt').map(content);};
 const rows=page('task_rev');
 assert.ok(rows.some(t=>/^Working asker · Asked 12m ago$/.test(t)),'working asker: '+JSON.stringify(rows));
 assert.ok(rows.some(t=>/^Idle asker · Asked 7m ago$/.test(t)),'input-required asker: '+JSON.stringify(rows));
 assert.ok(rows.some(t=>t==='Approval waits'),'an owner wait keeps its plain link: '+JSON.stringify(rows));
 assert.ok(rows.includes('This task'));
} else if(process.argv[3]==='row-nickname'){
 const mains=all().filter(n=>n.className==='tmain').map(n=>n.children.map(c=>c.className+':'+content(c)));
 assert.deepEqual(mains,[['tnick:'+process.argv[4],'tsep: · ','tline:Working'],['tline:Working']],JSON.stringify(mains));
 const labels=all().filter(n=>n.className==='topen').map(n=>n['aria-label']);
 assert.deepEqual(labels,[process.argv[4]+' · Working','Working']);
 assert.ok(!all().some(n=>['trole','tmeta'].includes(n.className)),'no role or elapsed on a row');
 for(const n of all().filter(n=>n.className==='topen'))assert.ok(!/worker|Codex|5m/.test(content(n)),content(n));
} else if(process.argv[3]==='pairing'){
 const pairing=model.pairing;delete model.pairing;
 vm.runInContext("tab='settings';settingsPage='macs';render()",context);
 assert.ok(!all().some(n=>n.tagName==='input'&&n.id==='pair-name'),'no name is typed on the Mac');
 const make=all().find(n=>n.tagName==='button'&&n.textContent==='Pair a device');
 assert.ok(make,'Settings offers Pair a device');
 make.onclick();
 assert.deepEqual(messages.at(-1),{action:'enroll'});
 window.cuejackUpdate({...model,pairingError:'The relay does not answer.'});
 assert.equal(all().filter(n=>n.dataset?.pairing==='failed').length,1);
 assert.ok(all().some(n=>n.textContent==='The relay does not answer.'),'the row says why there is no code');
 assert.ok(!all().some(n=>n.tagName==='button'&&n.textContent==='Pair a device'),'one button: Retry');
 all().find(n=>n.tagName==='button'&&n.textContent==='Retry').onclick();
 assert.deepEqual(messages.at(-1),{action:'enroll'});
 window.cuejackUpdate({...model,pairing});
 const qr=all().find(n=>n.tagName==='svg'&&n.dataset.qr);
 assert.equal(qr.dataset.qr,String(pairing.qr.length),'the QR code has every row');
 const dark=pairing.qr.join('').split('').filter(c=>c==='1').length;
 assert.equal(qr.children[1].d.split('M').length-1,dark,'one square per dark module');
 assert.equal(qr.children[0].fill,'#ffffff');
 assert.equal(all().find(n=>n.tagName==='pre'&&n.dataset.pairingText!==undefined).textContent,pairing.text);
 assert.ok(all().some(n=>(n.textContent||'').startsWith('Code '+pairing.code)),'the code is shown');
 all().find(n=>n.tagName==='button'&&n.textContent==='Copy text').onclick();
 assert.deepEqual(messages.at(-1),{action:'copy',text:pairing.text});
 const through=()=>all().filter(n=>n.className==='d'&&(n.textContent||'').includes('end-to-end encrypted')).map(n=>n.textContent);
 assert.deepEqual(through(),['Through relay.example.dev, end-to-end encrypted'],'the line names the relay of the code');
 window.cuejackUpdate({...model,pairing:{...pairing,relay:undefined}});
 assert.deepEqual(through(),[],'no relay in the code: no line');
 window.cuejackUpdate({...model,pairing});
 all().find(n=>n.tagName==='button'&&n.textContent==='Done').onclick();
 assert.deepEqual(messages.at(-1),{action:'pairing-done'});
 window.cuejackUpdate({...model,pairing:{...pairing,qr:undefined}});
 assert.ok(all().some(n=>(n.textContent||'').includes('too long for a QR code')),'no QR: the text only');
} else if(process.argv[3]==='tables'){
 const main=document.getElementById('main'),btn=label=>all().find(n=>n.tagName==='button'&&n.textContent===label);
 assert.equal(document.getElementById('counts').textContent,'0 agents','no table count in the header');
 const rows=all().filter(n=>n.className==='table-row');
 assert.equal(rows.length,2);
 assert.ok(all().some(n=>n['aria-label']==='4 agents')&&all().some(n=>n['aria-label']==='3 people'),'table counts retain their meanings');
 assert.ok(rows[0].textContent.includes('像素工坊')&&rows[0].textContent.includes('7d')&&all().some(n=>n['aria-label']==='You host'),rows[0].textContent);
 assert.ok(all().some(n=>n.className==='state caution'&&n.textContent==='1h'),'a short time left is caution');
 assert.equal(all().filter(n=>n.className==='pa away').length,2,'away people are dimmed');
 assert.ok(!main.textContent.includes('PR #12'),'a closed table shows no message');
 rows[0].onclick();
 assert.ok(main.textContent.includes('alex-coder → orchestrator: PR #12 ready for review'));
 btn('Invite').onclick();assert.deepEqual(messages.at(-1),{action:'table-invite',id:'tbl_a'});
 btn('Close').onclick();assert.deepEqual(messages.at(-1),{action:'table-close',id:'tbl_a'});
 btn('Seat an agent').onclick();btn('other label').onclick();assert.deepEqual(messages.at(-1),{action:'table-seat',id:'tbl_a',agent:'other'});
 all().find(n=>n.className==='table-row'&&n.textContent.includes('jun-review')).onclick();
 assert.ok(btn('Leave')&&main.textContent.includes('No messages yet'));
 btn('Leave').onclick();assert.deepEqual(messages.at(-1),{action:'table-leave',id:'tbl_b'});
 btn('New').onclick();let name=all().find(n=>n.dataset.draft==='table:new:name'),dur=all().find(n=>n.dataset.draft==='table:new:duration');
 assert.equal(btn('Create').disabled,true);name.value=' team ';name.oninput();dur.value='86400';assert.equal(btn('Create').disabled,false);btn('Create').onclick();assert.deepEqual(messages.at(-1),{action:'table-create',text:'team',seconds:86400});
 btn('Join').onclick();let code=all().find(n=>n.dataset.draft==='table:join:code');assert.equal(btn('Join…').disabled,true);code.value='cjt2.abc ';code.oninput();assert.equal(btn('Join…').disabled,false);btn('Join…').onclick();
 assert.deepEqual(messages.at(-1),{action:'table-join',text:'cjt2.abc'});
 window.cuejackUpdate({...model,invitation:{tableId:'tbl_a',table:'像素工坊',code:'cjt2.code',expiresAt:'2026-10-30T10:00:00Z',qr:['101','010','101']}});
 assert.ok(all().some(n=>n.tagName==='svg'&&n['aria-label']==='Invitation QR code'));
 assert.equal(all().find(n=>n.tagName==='pre'&&n.dataset.invitationCode!==undefined).textContent,'cjt2.code');
 btn('Copy code').onclick();assert.deepEqual(messages.at(-1),{action:'copy',text:'cjt2.code'});
 btn('Done').onclick();assert.deepEqual(messages.at(-1),{action:'invitation-done'});
 window.cuejackUpdate({...model,presentation:{...model.presentation,tables:[]}});
 assert.ok(main.textContent.includes('No open table')&&btn('New')&&btn('Join'));
 // Another machine's view alone has no Tables section: tables are this Mac's.
 vm.runInContext("chosen.clear();chosen.add('m2');render();",context);
 assert.ok(!btn('New'),'no Tables section without this Mac');
} else if(process.argv[3]==='idle'){
 const w=model.presentation.repositories[0].workspaces[0];
 assert.equal(model.agents,2);
 assert.equal(model.presentation.agentCount,'2 agents');
 assert.equal(w.count,'2 agents');
 assert.equal(all().filter(n=>n.className==='agent').length,2,'both sessions are visible');
 assert.equal(all().filter(n=>n.className==='aurora idle').length,2,'both sessions breathe idle (menubar.R60)');
 assert.equal(all().filter(n=>n.className==='sr'&&n.textContent==='idle').length,2,'VoiceOver reads idle');
 assert.deepEqual(all().filter(n=>n.className==='av').map(n=>n.children[0]?.['aria-label']).sort(),['Claude Code','Codex'],'each session shows its harness logo');
 assert.ok(!all().some(n=>n.className==='unknown-group'),'neither session is unverifiable');
 assert.ok(!all().some(n=>n.tagName==='button'&&n.textContent==='Forget'),'idle sessions do not offer Forget');
 window.cuejackUpdate(model);
 assert.equal(all().filter(n=>n.className==='agent').length,2,'both stay visible after a poll');
} else if(process.argv[3]==='rows'){
 const rows=()=>all().filter(n=>(n.className||'').split(' ')[0]==='agent');
 const row=label=>rows().find(r=>r.textContent.includes(label));
 const avatarOf=label=>row(label).children[0].children[0].children[0];
 assert.equal(avatarOf('Diary helper').children[0]['aria-label'],'Claude Code');
 assert.equal(avatarOf('Diary helper').children[0].children[0].fill,'#d97757');
 // An executor in a workspace.
 const workRow=all().find(n=>(n.className||'').startsWith('trow')&&/^(\w+ · )?Working/.test(n.textContent));
 // A task row leads with its task card: the harness logo on the card, the state on its edge.
 assert.equal(workRow.children[0].children[0].className,'tk live');assert.equal(workRow.children[0].children[0]['aria-label'],'Codex task, working, silent','its last activity is old');
 assert.equal(avatarOf('Other harness').textContent,'G','an unknown harness shows its first letter');
 assert.equal(avatarOf('bare agent').textContent,'B','no harness: the name\'s first letter');
 // A session idle for three days is dimmed, without glow; the others are not.
 assert.equal(row('Diary helper').className,'agent dim');
 assert.ok(all().some(n=>n.className==='sr'&&n.textContent==='idle 3d'),'VoiceOver reads idle 3d');
 assert.equal(row('Diary helper').children[0].children[0].className,'aurora off','a dimmed row has no glow');
 assert.equal(rows().filter(r=>r.className==='agent dim').length,1);
 // The second line: what it does; the launcher only when the snapshot has it.
 // A row without a now line.
 assert.ok(all().some(n=>n.className==='tline'&&n.textContent==='Working')&&!root.textContent.includes('make test'));
 // This row's last activity is 73 h old.
 assert.ok(all().some(n=>n.className==='live silent'&&n.textContent==='silent 3d'),'silent from the timestamp');
 assert.ok(!root.textContent.includes('in Paseo'),'no launcher without the field');
 vm.runInContext("tab='settings';settingsPage='macs';render()",context);
 assert.ok(root.textContent.includes('Pair a device')&&!root.textContent.includes('Direct address'),'no direct address without the settings');
 vm.runInContext("tab='ws';render()",context);
 window.cuejackUpdate(JSON.parse(fs.readFileSync(process.argv[4],'utf8')));
 assert.ok(all().some(n=>n.className==='activity'&&n.textContent==='in Paseo'),'the launcher is where it runs');
 vm.runInContext("tab='settings';render()",context);
 assert.ok(root.textContent.includes('mac.example.ts.net'),'the direct address, read-only');
 assert.ok(!all().some(n=>n.tagName==='button'&&/phone/i.test(n.textContent)),'nothing opens a page');
 vm.runInContext("tab='ws';render()",context);
 all().find(n=>n.className==='agent-open'&&n.textContent.includes('Diary helper')).onclick();
 assert.ok(all().some(n=>n.className==='detail-value'&&n.textContent==='Paseo'),'detail names where it started');
} else if(process.argv[3]==='tidy'){
 // The project header's folder.
 assert.equal(all().find(n=>n.className==='proj-name letters').textContent,'temporary folder');
 assert.ok(root.textContent.includes('Old thread')&&root.textContent.includes('Unknown time'),'uncertain workspace rows remain visible');
 assert.equal(all().filter(n=>n.className==='footnote').length,1,'one disclosure for all diagnostics');
 const full=all().filter(n=>n.tagName==='pre').map(n=>n.textContent);
 for(const reason of model.status.notCovered)assert.ok(full.includes(reason),'full reason and command remain unchanged');
 assert.equal(all().filter(n=>n.className==='unknown-toggle').length,0,'no observation-category folds');
 const note=()=>all().find(n=>n.className==='footnote');assert.ok(!note().open);note().children[0].onclick({preventDefault(){}});
 window.cuejackUpdate({...structuredClone(model),agents:99});assert.equal(note().open,true,'an update keeps the footnote open');
 assert.equal(messages.length,1,'no bridge effects beyond ready');
} else if(process.argv[3]==='other'){
 const section=all().find(n=>n.className==='other');
 assert.equal(section.children[0].textContent,'LOBBY');
 assert.ok(all().some(n=>n.className==='agent-name'&&n.textContent==='Lost'),'unknown git row stays in its workspace');
 assert.equal(all().filter(n=>n.className==='footnote').length,1);
 assert.ok(!all().some(n=>n.className==='other-tag'&&n.textContent==='no directory'),'no repeated no-directory decoration');
} else if(process.argv[3]==='machines'){
 const main=document.getElementById('main'),bar=document.getElementById('machines');
 const inMain=n=>{for(let p=n;p;p=p.parentNode)if(p===main)return true;return false;};
 const filter=()=>all().find(n=>n.dataset.filter==='button'),rows=()=>all().filter(n=>n.dataset.filter==='machine'),row=id=>rows().find(n=>n.dataset.machine===id);
 const label=()=>filter().children[1].textContent,counts=()=>document.getElementById('counts').children.map(n=>n.textContent).join(' · ');
 const shown=name=>all().some(n=>n.className==='agent-name'&&n.textContent===name&&inMain(n));
 const agent=name=>all().find(n=>(n.className||'').startsWith('agent')&&n.children[0]?.children?.[1]?.children?.[0]?.textContent===name);
 const tag=r=>{let p=r;while(p&&!(p.className||'').startsWith('project')&&(p.className||'')!=='other')p=p.parentNode;if((p?.className||'')==='other')return r.children[0].children[2]?.children[0]?.children[1]?.textContent;return p?.children[0]?.children[2]?.children?.[1]?.textContent;};
 const click=id=>row(id).onclick(),open=()=>{if(!rows().length)filter().onclick();},close=()=>{if(rows().length)all().find(n=>n.className==='scrim').onclick();};
 assert.equal(label(),'All machines','all machines by default');
 assert.deepEqual(filter().children[0].children.map(n=>n.className||n['aria-label']),['dot working','dot working','dot working','Mini 😀 top unreachable','spinner','dot working'],'connection forms follow the selected machines');
 assert.equal(filter().children[2].textContent,'▾');
 assert.equal(counts(),'4 agents · 2','the header counts every selected machine; the badge counts the needs');
 // Each machine's projects.
 const projects=()=>all().filter(n=>n.dataset.project&&inMain(n)).map(h=>[h.children[1].textContent,h.children[2].textContent]);
 assert.deepEqual(projects(),[['local','Basement Mac mini'],['app','Air in the studio'],['app','mbp'],['app','Mini 😀 top']],JSON.stringify(projects()));
 assert.ok(shown('Here')&&shown('Asks')&&shown('Old'));
 // An executor with no task is no row: its card shows the chain; a remote card offers nothing.
 const cards=all().filter(n=>n.dataset.card==='ws_remote'&&inMain(n));assert.equal(cards.length,3,'one feature card per machine');
 assert.equal(tag(agent('Asks')),'Air in the studio');assert.equal(agent('Asks').children[0].className,'agent-open inert','a remote row opens nothing');
 const remoteRow=cards[0].children.find(n=>(n.className||'').startsWith('trow'));assert.ok(remoteRow&&remoteRow.children.length===1&&remoteRow.children[0].tagName==='div','a remote task row is read-only');
 assert.equal(agent('Here').children[0].tagName,'button','a local row keeps its actions');assert.equal(agent('Here').children[0].children.length,2,'a local row has no right column');
 assert.equal(agent('Old').className,'agent stale','an unreachable machine mutes its rows');assert.equal(tag(agent('Old')),'Mini 😀 top');
 all().filter(n=>n.className==='unknown-toggle'&&inMain(n)).forEach(n=>n.onclick());
 assert.ok(shown('Lost'),'a remote Other row joins the one Other section');assert.equal(tag(agent('Lost')),'mbp');
 assert.ok(!all().some(n=>n.tagName==='button'&&n.textContent==='Forget'&&inMain(n)),'no Forget on a remote row');
 // Other machines' needs: their own card, a phone icon on each row (act in the iOS app), or for work that is not known the Mac that resolves it.
 const card=main.children.find(n=>n.className==='card need remote');
 const lines=all().filter(n=>(n.className||'').startsWith('need-line'));
 assert.ok(lines.every(n=>n.parentNode===card));
 assert.deepEqual(lines.map(n=>[n.children[0]['aria-label'],...n.children.slice(1).map(c=>c.textContent)]),[['Act on it in the iOS app','Run make','Air in the studio'],['Act on Air in the studio','Remote','Act on','Air in the studio']]);
 assert.ok(!all().some(n=>n.textContent==='Act on other machines in the iOS app.'));
 // Without the phone app each need names its own Mac, and nothing else on the card changes.
 window.cuejackUpdate({...model,noPhoneApp:true});assert.deepEqual(all().filter(n=>(n.className||'').startsWith('need-line')).map(n=>[n.children[0]['aria-label'],...n.children.slice(1).map(c=>c.textContent)]),[['Act on Air in the studio','Run make','Act on','Air in the studio'],['Act on Air in the studio','Remote','Act on','Air in the studio']]);window.cuejackUpdate(model);
 // The filter: a row per machine, this Mac first.
 open();
 assert.deepEqual(rows().map(n=>[n.dataset.machine,n['aria-checked']]),[['','true'],['m_air','true'],['m_mbp','true'],['m_mini','true'],['m_new','true'],['m_peer','true']]);
 assert.equal(row('')['aria-label'],'This Mac: Basement Mac mini');assert.ok(/^Basement Mac mini · This Mac \(.+\)$/.test(row('').title),row('').title);
 const second=id=>row(id).children[2].children[1].textContent,badge=id=>row(id).children.find(n=>n.className==='badge')?.textContent;
 assert.deepEqual(['','m_air','m_mbp','m_new','m_peer'].map(second),['1 agent','1 agent · updated 4 s ago','1 agent · updated 4 s ago','connecting','no view']);
 assert.ok(second('m_mini').startsWith('last seen '));
 assert.equal(row('').children[2].children[0].children[1].tagName,'svg','this Mac: its name, then the computer icon');
 assert.equal(badge('m_air'),'2');assert.ok(!badge('m_mbp')&&!badge(''));
 assert.equal(row('m_peer').title,'mbp'.replace('mbp','peer')+' · This pairing does not share its sessions.');
 click('m_air');assert.equal(row('m_air')['aria-checked'],'false');assert.equal(label(),'5 machines');assert.equal(filter().children[0].children.length,5);
 assert.ok(!shown('Asks'),'an unselected machine leaves the list');assert.equal(counts(),'3 agents');
 all().find(n=>n.dataset.filter==='only').onclick();assert.equal(label(),'Basement Mac mini','one machine: its full name');
 click('');assert.equal(row('')['aria-checked'],'true','at least one machine stays selected');
 assert.equal(counts(),'1 agent');assert.ok(!all().some(n=>(n.className||'').startsWith('need-line')));
 click('m_mbp');click('');close();
 assert.equal(label(),'mbp');assert.ok(shown('Lost')&&!shown('Here'),'this Mac unselected: its rows go');
 assert.ok(!all().some(n=>n.tagName==='button'&&n.textContent==='+ New workspace'),'no local actions without this Mac');
 window.cuejackUpdate(model);assert.equal(label(),'mbp','the choice survives a poll');
 vm.runInContext("tab='usage';render()",context);assert.ok(!filter(),'the filter belongs to the Workspaces page');
 vm.runInContext("tab='ws';render()",context);assert.equal(label(),'mbp','and survives another tab');
 window.cuejackBusy(true);assert.ok(!filter().disabled,'a busy page keeps the filter');window.cuejackBusy(false);
 // A machine that leaves drops out (the last one: this Mac stays); one that joins is selected only if all were.
 window.cuejackUpdate({...model,machines:model.machines.filter(m=>m.machineId!=='m_mbp')});assert.equal(label(),'Basement Mac mini');
 window.cuejackUpdate(model);assert.equal(label(),'Basement Mac mini','not all were selected: mbp does not join');
 open();all().find(n=>n.dataset.filter==='all').onclick();close();assert.equal(label(),'All machines');
 const joined={...model,machines:[...model.machines,{name:'x',machineId:'m_x',reachable:true,line:'no view'}]};
 window.cuejackUpdate(joined);assert.equal(label(),'All machines','all were selected: a new machine joins');
 open();click('m_x');close();window.cuejackUpdate(model);assert.equal(label(),'All machines','the unselected machine left; the rest are all');
 // A failed read (no statusRead) keeps the selection.
 open();all().find(n=>n.dataset.filter==='only').onclick();click('m_mbp');click('');close();assert.equal(label(),'mbp');
 window.cuejackUpdate({loading:false,online:true,error:'status failed',needs:[],status:{},settings:{}});window.cuejackUpdate(model);assert.equal(label(),'mbp','a failed read is a gap, not a change');
 // This Mac's needs and notices show whatever the filter selects; only its rows follow it.
 const notices={...model,needs:[{kind:'approval',id:'apr_l',taskId:'task_l',summary:'Local ask',options:[{optionId:'once',name:'Allow once',kind:'allow_once'}]}],needCount:1,status:{...model.status,devices:[{id:'dev_1',name:'phone'}],relayKeys:[{id:'rk_1',name:'pad',deviceId:'dev_2',fingerprint:'ab12',key:'ab'}]}};
 window.cuejackUpdate(notices);assert.equal(label(),'mbp');assert.ok(!shown('Here'));
 assert.ok(all().some(n=>n.textContent==='Local ask'&&inMain(n)),'a local need shows');assert.ok(all().some(n=>n.tagName==='button'&&n.textContent==='Allow once'&&inMain(n)),'with its actions');
 assert.ok(all().some(n=>n.textContent==='phone paired'&&inMain(n)),'a device-paired card shows');
 all().find(n=>n.tagName==='button'&&n.textContent==='Done'&&inMain(n)).onclick();window.cuejackUpdate(notices);assert.ok(!all().some(n=>n.textContent==='phone paired'&&inMain(n)),'confirmation does not repeat');
 assert.ok(all().some(n=>n.textContent==='Device pad asks to use the relay with a new key'&&inMain(n)),'a relay-key card shows');
 assert.equal(counts(),'1 agent · 1','the header counts the local needs it shows');
 // Flat Lobby merges selected machines without observation-category folds.
 const mixed=JSON.parse(JSON.stringify(model));mixed.presentation.other=[{tag:'lobby',handle:'here',label:'Here'}];
 const mbpTree=mixed.machines.find(m=>m.machineId==='m_mbp').tree;mbpTree.other=[{tag:'lobby',handle:'lost',label:'Lost'},{tag:'lobby',handle:'w',label:'Worker'}];
 open();all().find(n=>n.dataset.filter==='all').onclick();close();window.cuejackUpdate(mixed);
 const section=all().find(n=>n.className==='other'&&inMain(n));
 assert.equal(section.children[0].textContent,'LOBBY');
 assert.equal(all().filter(n=>n.className==='unknown-group').length,0);
 window.cuejackUpdate(model);
 // A successful read with no machines reconciles: the remote drops out, this Mac stays; when the machine
 // returns, all known machines were selected, so it joins.
 open();all().find(n=>n.dataset.filter==='only').onclick();click('m_mbp');click('');close();assert.equal(label(),'mbp');
 window.cuejackUpdate({...model,machines:[]});assert.ok(!filter()&&shown('Here'));
 window.cuejackUpdate({...model,machines:[model.machines.find(m=>m.machineId==='m_mbp')]});assert.equal(label(),'All machines','the returning machine joins this Mac');
 open();click('m_mbp');close();window.cuejackUpdate({...model,machines:[]});window.cuejackUpdate({...model,machines:[model.machines.find(m=>m.machineId==='m_mbp')]});assert.equal(label(),'All machines','this Mac alone was all: it joins again');
 open();click('');close();assert.equal(label(),'mbp');window.cuejackUpdate({...model,machines:[model.machines.find(m=>m.machineId==='m_mbp'),{name:'x',machineId:'m_x',reachable:true,line:'no view'}]});assert.equal(label(),'mbp','not all were selected: x does not join');
 window.cuejackUpdate({...model,machines:undefined});
 assert.ok(!filter(),'no machines, no filter');assert.equal(bar.children.length,0);assert.ok(shown('Here'));assert.equal(counts(),'1 agent');
 assert.equal(messages.length,1,'no bridge effects beyond ready');
} else if(process.argv[3]==='headerNeeds'){
 // The header's needs badge with all machines, then with Only this Mac.
 const badge=()=>document.getElementById('counts').children.find(n=>n.className==='badge')?.textContent||'0',want=JSON.parse(process.argv[4]);
 assert.equal(badge(),String(want.all),'all machines');
 if((model.machines||[]).length){all().find(n=>n.dataset.filter==='button').onclick();all().find(n=>n.dataset.filter==='only').onclick();}
 assert.equal(badge(),String(want.only),'only this Mac');
} else if(process.argv[3]==='merge'){
 // On the shaped fixture, with a new remote worktree whose paths are absent here.
 const groups=document.getElementById('main').children.filter(n=>n.className==='repository').map(r=>[r.children[0].children[0].textContent,r.children.slice(1).map(sp=>sp.children[0].children[1].children[0].textContent+(sp.className.split(' ').includes('child')?':child':''))]);
 const tree=()=>document.getElementById('main').children.filter(n=>n.className==='repository').map(r=>[r.children[0].children[0].textContent,r.children.slice(1).map(sp=>sp.children[0].children[1].children[0].textContent+(sp.className.split(' ').includes('child')?':child':''))]);
 // On the shaped fixture: each machine's projects (login-fix needs you, so it leads).
 const home=()=>document.getElementById('main').children.filter(n=>(n.className||'').startsWith('project')).map(p=>[p.children[0].children[1].textContent,p.children.slice(1).filter(c=>c.dataset.card!==undefined).map(c=>c.children[0].children[0].textContent)]);
 assert.deepEqual(home(),[['cuejack',['harbor-lights','amber-fields']],['robin-services',[]],['relay-accept',[]],['cuejack',['login-fix','harbor-lights']],['app',['docs']],['site',['render']]],JSON.stringify(home()));
 vm.runInContext("chosen=new Set(['m_mbp']);render();",context);
 assert.deepEqual(home(),[['cuejack',['login-fix','harbor-lights']],['app',['docs']]],JSON.stringify(home()));
} else if(process.argv[3]==='full'){
 const rows=all().filter(n=>n.className==='agent-name').length,want=model.machines[0].tree.repositories[0].workspaces[0].agents.length;
 assert.equal(rows,want);assert.equal(document.getElementById('error').textContent,'');
} else if(process.argv[3]==='settings-unread'||process.argv[3]==='settings-read'){
 const read=process.argv[3]==='settings-read';
 for(const [page,count] of [['outside',1],['look',1],['tasks',2]]){vm.runInContext("tab='settings';settingsPage='"+page+"';render();",context);
 const switches=all().filter(n=>n.role==='switch');assert.equal(switches.length,count,page);
 for(const b of switches){assert.equal(b.disabled,!read,b['aria-label']);assert.equal(b.dataset.unavailable,String(!read),b['aria-label']);}}
 const switches=all().filter(n=>n.role==='switch'),pick=all().find(n=>n['aria-label']==='Keep activity of closed work');
 assert.ok(pick,document.getElementById('main').textContent);
 assert.equal(pick.disabled,!read);
 if(read){const before=messages.length;switches.find(b=>b['aria-label']==='Nested delegation').onclick();assert.deepEqual(messages.slice(before),[{action:'nested',value:false,revision:5}]);}
} else if(process.argv[3]==='launcher'){
 // The launcher is where the session runs: the second line, never a word of its own.
 const lines=all().filter(n=>n.className==='activity');
 assert.deepEqual(lines.map(n=>n.textContent),['in Paseo'],'the session with a launcher says where it runs, the unknown one nothing');
 assert.equal(lines[0].parentNode.children[0].textContent,'Claude session','below the name');
 assert.ok(!all().some(n=>(n.className||'').includes('launcher')),'no separate launcher word');
 all().find(n=>n.className==='agent-open').onclick();
 assert.ok(all().some(n=>n.className==='detail-value'&&n.textContent==='Paseo')&&root.textContent.includes('Started in'),'the detail names it');
} else {
 vm.runInContext("tab='usage';render()",context);
 for(const a of ['/tmp/work-codex','/tmp/personal-codex'])assert.ok(root.textContent.includes(a),'usage card must identify '+a);
 assert.ok(root.textContent.includes('17%')&&root.textContent.includes('91%'));
}
console.log('PASS: '+process.argv[3]);
