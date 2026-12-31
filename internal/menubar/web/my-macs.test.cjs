// Settings › My Macs and the settings that sync changed: node my-macs.test.cjs MODEL OFFLINE.
// MODEL comes from the Go shaping and OFFLINE from a failed poll (TestWebMyMacs). A synthetic DOM runs the actual embedded
// script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){},add(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 getAttribute(k){return this[k];}
 get parentElement(){return this.parentNode;}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);}
function all(from=root){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(from);return nodes;}
const on={},fire=(kind,e={})=>on[kind]?.forEach(f=>f({target:{},preventDefault(){this.defaultPrevented=true;},...e}));
const document={addEventListener:(kind,f)=>(on[kind]??=[]).push(f),querySelector:()=>null,activeElement:null,createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const timers=[],posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(JSON.parse(raw))}}}};
const context=vm.createContext({window,document,console,Map,Set,setTimeout:f=>timers.push(f),clearTimeout(){}});
const html=fs.readFileSync(__dirname+'/index.html','utf8');vm.runInContext(html.match(/<script>([\s\S]*?)<\/script>/)[1],context);
const model=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));
const update=m=>window.cuejackUpdate(structuredClone(m));
const show=(m,page='macs')=>{update(m);vm.runInContext("tab='settings';settingsPage='"+page+"';render();",context);};
const rows=()=>all().filter(n=>n.dataset.mac!==undefined);
const row=name=>rows().find(r=>all(r).some(n=>n.className==='t'&&n.textContent.startsWith(name)));
const buttons=r=>all(r).filter(n=>n.tagName==='button'&&n.className!=='mac-name').map(b=>b.textContent);
const rename=name=>all(row(name)).find(n=>n.className==='mac-name');
const press=(from,label)=>{const b=all(from).find(n=>n.tagName==='button'&&n.textContent===label);assert.ok(b,'a button '+label);b.onclick();};
// The first page's rows, each with its state, and each page's title.
const pageRow=id=>all().find(n=>n.dataset.page===id);
show({...model,conflicts:undefined},'');
assert.deepEqual(all().filter(n=>n.dataset.page!==undefined).map(n=>n['aria-label']),JSON.parse(process.argv[5]));
show(model,'');assert.equal(pageRow('macs')['aria-label'],'Macs and phones, 4 changed by sync');
for(const [macs,devices,want] of [[undefined,undefined,'1 Mac · no phone'],[model.macs.slice(0,1),[{id:'d',name:'p'}],'1 Mac · 1 phone'],[Array.from({length:10},(_,i)=>({...model.macs[1],ref:'pair_'+i})),[{id:'d'},{id:'e'}],'10 Macs · 2 phones']]){show({...model,conflicts:undefined,macs,devices},'');assert.equal(pageRow('macs')['aria-label'],'Macs and phones, '+want);}
show({...model,unread:['devices']},'');assert.equal(pageRow('macs')['aria-label'],'Macs and phones, Not read');
// A build without the phone app offers no phone and says no word of one: a device that the CLI paired can still be revoked,
// a page with nothing on it says how to pair a Mac, and what is not read is not said to be absent.
{const none={...model,noPhoneApp:true,conflicts:undefined,directAddress:undefined},text=()=>document.getElementById('main').textContent,page=m=>{show({...none,...m},'');const row=pageRow('macs')['aria-label'];show({...none,...m});assert.ok(!/phone|Pair a device|No paired devices/i.test(row+text()),row+text());return [row,all().filter(n=>n.className==='glabel').map(n=>n.textContent),text()];};
 let [row_,groups]=page({devices:undefined});assert.equal(row_,'Macs, '+model.macs.length+' Macs');assert.deepEqual(groups,['All my Macs']);
 [row_,groups]=page({macs:undefined,devices:undefined});assert.equal(row_,'Macs, 1 Mac');assert.deepEqual(groups,['This Mac']);assert.ok(text().includes('No other MacPair one in a terminal: cuejack machine invite --name NAME'));
 [row_,groups]=page({devices:[{id:'d',name:'Tablet'}]});assert.deepEqual(groups,['All my Macs','This Mac']);assert.ok(text().includes('TabletRevoke…'));
 page({macs:undefined,devices:undefined,unread:['macs']});assert.ok(!text().includes('No other Mac'));
 page({macs:undefined,devices:undefined,directAddress:'mac.example.ts.net'});assert.ok(text().includes('mac.example.ts.net'));}
// Each group's label says which Macs its settings reach, as the owner document says (LABELS: action to label). A setting
// that is not on that list fails.
{const labels=JSON.parse(process.argv[4]),seen=new Set();
 for(const page of ['','agents','macs','outside','tasks','look','notify','about']){show(model,page);let label='';
  for(const n of document.getElementById('main').children){const l=all(n).find(x=>x.className==='glabel');if(l){label=l.textContent;continue;}
   for(const c of all(n)){const action=c.dataset.action;if(c.role!=='switch'&&c.tagName!=='select'&&action!=='theme'&&action!=='machine-rename')continue;if(c['aria-label']==='App')continue;
    // This Mac's own name stands with this Mac, though every Mac shows it.
    if(c.parentNode.dataset.name==='this'){assert.equal(label,'This Mac');continue;}
    assert.equal(label,labels[action],page+': '+(action||c['aria-label']));seen.add(action);}}}
 assert.deepEqual([...seen].sort(),Object.keys(labels).sort(),'every setting shows');}
const groupRows=id=>{const label=all().find(n=>n.dataset.group===id),head=label.parentNode.className==='ghead'?label.parentNode:label,siblings=head.parentNode.children;return siblings[siblings.indexOf(head)+1];};
// A stored old notification mode.
show({...model,settings:{...model.settings,notificationMode:'all'}},'tasks');
assert.ok(!all().some(n=>n['aria-label']==='Notifications'),'a notification mode control');
// The caption sits on the header row: a dot and a short state for All my Macs; This Mac has none.
const head=id=>all().find(n=>n.dataset.group===id).parentNode,caption=id=>{const h=head(id);return h.className==='ghead'?all(h).find(n=>n.className==='gcap'):undefined;};
show(model,'tasks');const dot=()=>all(caption('owner-settings')).find(n=>n.className?.startsWith('dot'))?.className;
assert.equal(caption('owner-settings').textContent,'5 Macs not synced');assert.equal(dot(),'dot wait');
show({...model,here:'mac-mini'},'');assert.equal(caption('local-settings'),undefined);assert.equal(all().find(n=>n.dataset.name==='this').textContent,'Namemac-mini');
show({...model,macs:[...model.macs.filter(m=>m.this||m.tone==='ok'),{name:'Old sync',ref:'pair_old',line:'Synced · 3 h ago',tone:'ok',age:'3 h ago',syncedAt:'2026-10-30T09:00:00Z'}]},'tasks');
assert.equal(caption('owner-settings').textContent,'synced 3 h ago');assert.equal(dot(),'dot working');
show({...model,macs:model.macs.filter(m=>m.this||m.tone==='ok'||m.name==='Air')},'tasks');assert.equal(caption('owner-settings').textContent,'1 Mac not synced');
show({...model,macs:[]},'tasks');assert.equal(caption('owner-settings'),undefined,'no pairing: no caption');
// The real failed poll (Controller.Poll, socket missing): the daemon banner speaks; no sync caption.
show(JSON.parse(fs.readFileSync(process.argv[3],'utf8')),'tasks');assert.equal(caption('owner-settings'),undefined,'offline: no caption');
// The lines, with no button: the name is the only control.
show({...model,conflicts:undefined});
assert.ok(all().some(n=>n.dataset.group==='macs'&&n.textContent==='All my Macs'),'the Macs, whose names every Mac shows');
const want=[['mac-mini · this Mac','Synced',''],['MacBook Pro',/^Synced · (just now|\d+ min ago)$/,'ok'],
 ['work-mini',/^Offline · last synced (yesterday|\d+ days ago)$/,''],['Lab Mac','Not synced · that Mac was restored','wait'],['Studio',/^Not synced · its settings are too large · last synced/,'warn'],
 ['Air','Not synced · its settings cannot be applied here','warn'],['Spare','Checking','']];
assert.equal(rows().length,want.length);
for(const [name,line,tone] of want){const r=row(name),t=all(r).find(n=>n.className==='t'),d=all(r).find(n=>n.className?.startsWith('d'));
 assert.equal(t.textContent,name);if(line instanceof RegExp)assert.match(d.textContent,line);else assert.equal(d.textContent,line,name);
 assert.deepEqual(buttons(r),[],name);assert.equal(rename(name)?.['aria-label'],name.endsWith('this Mac')?undefined:'Rename '+name,'menubar.R130: this Mac renames in This Mac only');assert.equal(d.className,'d'+(tone?' '+tone:''),name+' tone');}
assert.equal(all().filter(n=>n.className==='sync-toggle').length,0,'no conflicts: no count');
// Rename in place.
const editor=()=>all().find(n=>n.tagName==='input'&&n.dataset.draft?.startsWith('rename:'));
rename('MacBook Pro').onclick();assert.equal(editor().value,'MacBook Pro');assert.equal(editor().dataset.draft,'rename:pair_mbp');
editor().value='  Robin MacBook ';
show(model);assert.equal(editor().value,'  Robin MacBook ','the edit survives a poll');
press(all().find(n=>n.dataset.mac==='pair_mbp'),'Save');assert.deepEqual(posted.at(-1),{action:'machine-rename',id:'pair_mbp',text:'Robin MacBook'});assert.equal(editor(),undefined);
show({...model,here:'mac-mini',host:'macmini'},'');all().find(n=>n.dataset.name==='this').children.find(n=>n.tagName==='button').onclick();assert.equal(editor().value,'mac-mini','a new edit starts at the name');assert.equal(editor().placeholder,'macmini','the default name is the placeholder');assert.equal(editor().dataset.draft,'rename:name');
// Keys of an input method composing (Chinese names) neither save nor cancel; committed ones do.
editor().value='工作室';const n2=posted.length;
for(const e of [{key:'Enter',isComposing:true,keyCode:229},{key:'Enter',keyCode:229},{key:'Process',keyCode:229},{key:'Escape',isComposing:true,keyCode:229},{key:'Escape',keyCode:229}]){editor().onkeydown(e);fire('keydown',e);}
assert.equal(posted.length,n2,'a composing key sent nothing');assert.equal(editor()?.value,'工作室','a composing key kept the edit open');
editor().onkeydown({key:'Enter',isComposing:false,keyCode:13});assert.deepEqual(posted.at(-1),{action:'machine-rename',text:'工作室'});assert.equal(editor(),undefined);
show(model);rename('Air').onclick();fire('keydown',{key:'Escape',keyCode:27,target:editor()});assert.equal(posted.length,n2+1,'Escape sends nothing');assert.equal(editor(),undefined,'Escape closes the edit');
rename('Air').onclick();const n1=posted.length;press(all().find(n=>n.dataset.mac==='pair_bad'),'Cancel');assert.equal(posted.length,n1,'Cancel of a rename sends nothing');assert.equal(editor(),undefined);
// The settings that sync changed, through polls.
const toggle=()=>all().find(n=>n.className==='sync-toggle');
const conflicts=()=>all().filter(n=>n.dataset.conflict!==undefined);
assert.ok(toggle().textContent.startsWith('4 settings changed by sync'));assert.equal(toggle()['aria-expanded'],'false');assert.equal(conflicts().length,0);
toggle().onclick();assert.equal(toggle()['aria-expanded'],'true');
show(model);assert.equal(conflicts().length,4,'open through a poll');
assert.deepEqual(conflicts().map(r=>all(r).find(n=>n.className==='t').textContent),['Name of mac-mini','Name of MacBook Pro','Name of Studio Mac Pro in the back office','Name of Air']);
const change=r=>all(r).find(n=>n.className==='d').textContent;
assert.match(change(conflicts()[0]),/^Basement Mac mini → mac-mini from MacBook Pro, (just now|\d+ min ago)$/);
assert.match(change(conflicts()[1]),/^MacBook Pro → not set from MacBook Pro, /);
assert.match(change(conflicts()[3]),/^not set → Air from work-mini, /);
// Text links on the setting's line, Use mine first, no filled buttons; labels name the setting.
const links=r=>all(r).filter(n=>n.tagName==='button');
assert.deepEqual(links(conflicts()[0]).map(b=>b.textContent),['Use mine','Dismiss']);
assert.deepEqual(links(conflicts()[0]).map(b=>b.className),['conflict-act mine','conflict-act']);
assert.deepEqual(links(conflicts()[2]).map(b=>b['aria-label']),['Use mine for Name of Studio Mac Pro in the back office','Dismiss Name of Studio Mac Pro in the back office']);
assert.ok(links(conflicts()[0]).every(b=>b.parentNode.parentNode.className==='conflict-head'),'the links are on line 1');
assert.equal(all(conflicts()[0]).find(n=>n.className==='conflict-acts').textContent,'Use mine·Dismiss');
press(conflicts()[0],'Use mine');assert.deepEqual(posted.at(-1),{action:'sync-use-mine',key:'machineNames/m_self'});
press(conflicts()[3],'Dismiss');assert.deepEqual(posted.at(-1),{action:'sync-dismiss',key:'machineNames/m_air'});
show({...model,conflicts:model.conflicts.slice(0,1)});assert.ok(toggle().textContent.startsWith('1 setting changed by sync'));assert.equal(conflicts().length,1);
toggle().onclick();assert.equal(conflicts().length,0,'closed again');
// Without a pairing there is no group.
show({...model,macs:undefined,conflicts:undefined});
assert.equal(all().filter(n=>n.dataset.group==='macs').length,0);
// Escape from any control of an open edit ends the edit only; the next one leaves the page.
show(model);rename('Air').onclick();fire('keydown',{key:'Escape',target:all().find(n=>n.tagName==='button'&&n.textContent==='Cancel')});assert.equal(editor(),undefined);assert.equal(vm.runInContext('settingsPage',context),'macs');
fire('keydown',{key:'Escape',repeat:true});assert.equal(vm.runInContext('settingsPage',context),'macs','a held Escape does not leave too');fire('keydown',{key:'Escape'});assert.equal(vm.runInContext('settingsPage',context),'');
// No two controls of a page share a key, also when their items have the same words: the focus never moves to another item.
{const peer=model.macs.find(m=>!m.this),folder={name:'Studio',state:'denied',pane:'x-apple.systempreferences:a',uses:[]};
 const same={...model,settingsRead:true,directAddress:'x',macs:[model.macs[0],{...peer,name:'Studio'},{...peer,name:'Studio',ref:'pair_other'}],conflicts:['a','b'].map(k=>({...model.conflicts[0],key:'machineNames/'+k,setting:'Name of Studio'})),
  grants:['g1','g2'].map(id=>({id,name:'ChatGPT',risky:'ask',wakes:'x'})),devices:['d1','d2'].map(id=>({id,name:'iPhone',createdAt:''})),mcp:{note:'n',clients:['a','b'].map(c=>({client:c,name:'App',where:'w',text:'t'}))},
  setup:{integrations:['claude','codex'].map(h=>({harness:h,name:'Agent',state:'outdated',delivery:'push'})),permissions:{folders:[folder,{...folder,name:'Volume "Studio"'},{...folder,name:'b',state:'used, not checked'}]}}};
 vm.runInContext('conflictsOpen=true',context);let ids=0;const words=[],unread=['settings','macs','grants','devices','setup','service'],pairing={code:'A-B',expiresAt:'2026-11-01T10:10:00Z',text:'cjp2.x'};
 for(const [state,m,edit] of [['to fix',same],['not read',{...same,unread}],['an edit',same,true],['an edit, not read',{...same,unread},true],['a code',{...same,pairing}],['a copy that failed',same]])
  for(const page of ['','agents','macs','outside','tasks','look','notify','about']){show(m,page);vm.runInContext((state.startsWith('a copy')?"copyFailed='a';":"copyFailed='';")+"renaming='"+(edit?page==='macs'?'pair_other':page?'':'name':'')+"';render();",context);const seen=new Set(),where=state+' '+page+': ';
   for(const n of all(document.getElementById('main')).filter(n=>['button','select','summary','input','textarea','a'].includes(n.tagName)||n.tabIndex>=0)){n.tagName=n.tagName.toUpperCase();const key=context.controlKey(n);n.tagName=n.tagName.toLowerCase();
    assert.ok(key,where+'no id for '+(n['aria-label']||n.textContent));assert.ok(!seen.has(key),where+'two controls with '+key);seen.add(key);words.push(n.textContent);ids++;}}
 for(const w of ['Save','Cancel','Retry','Retry Copy','Done','Copy text'])assert.ok(words.includes(w),w+' was not checked');
 // An edit ends with its Mac, so the next Escape leaves the page.
 show(same);vm.runInContext("renaming='pair_other';render();",context);assert.ok(editor());show({...same,macs:same.macs.slice(0,2)});assert.equal(vm.runInContext('renaming',context),'');fire('keydown',{key:'Escape'});assert.equal(vm.runInContext('settingsPage',context),'');
 assert.ok(ids>50,String(ids));
 // The rows of Outside agents say what its page says.
 for(const [cloudIngress,cloudURL,want,line] of [[false,'','Closed','Agents such as'],[true,'','Opens after restart','On; it opens'],[false,'https://r/x','Closes after restart','Off; it closes'],[true,'https://r/x','Open','Agents such as']]){
  const m={...model,grants:[],settings:{...model.settings,cloudIngress},status:{...model.status,cloudURL}};show(m,'');assert.equal(pageRow('outside')['aria-label'],'Outside agents, '+want);show(m,'outside');assert.ok(document.getElementById('main').textContent.includes(line),want);}
 show({...model,unread:['settings']},'');assert.equal(pageRow('macs')['aria-label'],'Macs and phones, Not read','the direct address is a setting');}
// A press on a row while this Mac's name is edited: the pressed row stays in the page until its click, which opens it.
(async()=>{show(model,'');all().find(n=>n.dataset.name==='this').children.find(n=>n.tagName==='button').onclick();const tasks=pageRow('tasks');timers.length=0;
 fire('pointerdown');editor().onblur();await null;await null;assert.equal(pageRow('tasks'),tasks,'the pressed row is not replaced');fire('pointerup');tasks.onclick();timers.forEach(f=>f());assert.equal(vm.runInContext('settingsPage',context),'tasks');assert.equal(editor(),undefined);
console.log('PASS: My Macs lines and tones with no button, Rename by the name (IME keys ignored), the settings that sync changed with Use mine and Dismiss');})().catch(e=>{console.error(e);process.exit(1);});
