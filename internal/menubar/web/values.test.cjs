// A synthetic DOM runs the actual embedded script, without WebKit or a GUI.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.style={};this.value='';this.checked=false;this.disabled=false;this.scrollTop=0;this.classList={toggle(){}};}
 get textContent(){return this._text||this.children.map(n=>n.textContent||'').join('');}
 set textContent(value){this.replaceChildren();this._text=String(value);}
 append(...nodes){for(const n of nodes){n.parentNode=this;this.children.push(n);}}
 prepend(n){n.parentNode=this;this.children.unshift(n);}
 replaceChildren(...nodes){this._text='';this.children.forEach(n=>n.parentNode=null);this.children=[];this.append(...nodes);}
 setAttribute(k,v){this[k]=v;}
 getAttribute(k){return this[k];}
 focus(){}
 scrollIntoView(){}
 setSelectionRange(){}
 remove(){this.parentNode.children=this.parentNode.children.filter(n=>n!==this);this.parentNode=null;}
}
// One page instance: its own DOM, bridge and script; Clock replaces Date (a reload is a second instance).
function page(Clock=Date,timers=null){
const root=new Node('body');
for(const id of ['counts','now','daemon','version','error','notice','machines','main','busy','quit']){const n=new Node(id==='quit'?'button':'div');n.id=id;root.append(n);}
const tabs={};for(const tab of ['ws','usage','settings']){const n=new Node('button');n.dataset.tab=tab;root.append(n);tabs[tab]=n;}
function all(from=root){const nodes=[];function visit(n){nodes.push(n);n.children.forEach(visit);}visit(from);return nodes;}
const document={activeElement:null,body:{classList:{contains:()=>false,toggle(){}}},createElement:tag=>new Node(tag),createElementNS:(ns,tag)=>new Node(tag),getElementById:id=>all().find(n=>n.id===id),
 querySelectorAll:selector=>all().filter(n=>selector==='button'?n.tagName==='button':selector==='[data-tab]'?n.dataset.tab!==undefined:selector==='[data-draft]'?n.dataset.draft!==undefined:false)};
const posted=[],window={webkit:{messageHandlers:{cuejack:{postMessage:raw=>posted.push(JSON.parse(raw))}}}};
vm.runInContext(fs.readFileSync(__dirname+'/index.html','utf8').match(/<script>([\s\S]*?)<\/script>/)[1],vm.createContext({window,document,console,Map,Set,Date:Clock,...(timers?{setTimeout:(fn,ms)=>timers.push({fn,ms}),clearTimeout:id=>{timers[id-1].cleared=true;}}:{})}));
return {window,posted,tabs,all};}
// What a task gave and what it waits for, on its row, its member, that member in a cut status and its page: the words and
// faces that each cell of the table wants: node values.test.cjs CELLS (TestTaskValuesAreOneEverywhere).
// The cells' own time.
class Noon extends Date{constructor(...a){super(...(a.length?a:[Noon.now()]));}static now(){return Date.parse('2026-11-03T10:00:00Z');}}
const {cells,models}=JSON.parse(fs.readFileSync(process.argv[2],'utf8')),cls=(n,c)=>String(n.className||'').split(' ').includes(c),content=n=>n?.textContent||'';
for(const {name,want,peer} of cells){
 const m=models[name],show=x=>{const p=page(Noon);p.window.cuejackUpdate(JSON.parse(JSON.stringify(x)));return p;};
 const seen=(n,all)=>({faces:all(n).map(x=>x.dataset.face).filter(Boolean),chip:content(all(n).find(x=>cls(x,'chip'))),pill:content(all(n).find(x=>cls(x,'pill')))});
 let p=show(m.home),row=p.all().find(n=>n.dataset.task==='t'&&cls(n,'trow'));assert.ok(row,name+': a row');
 let r=seen(row,p.all);assert.deepEqual([r.faces[0],r.chip,r.pill],cells.find(c=>c.name===name).row.need||!want.pageSays?[want.face,want.chip||'',want.action||'']:[want.face,'',''],name+': the row');
 for(const [place,x] of peer?[]:[['member',m.home],['cut',m.cut]]){
  p=show(x);p.all().find(n=>cls(n,'swchev')).onclick();
  const mem=p.all().find(n=>cls(n,'mem')),s=seen(mem,p.all),st=p.all(mem).find(n=>cls(n,'st'));
  assert.deepEqual([s.faces[0],s.chip,s.pill],[want.face,want.chip||'',want.action||''],name+': the '+place);
  assert.equal(content(st).replace('Finalizer','').replace(/Succeeded$/,want.words==='Succeeded'?'Succeeded':''),want.words,name+': the '+place+"'s words");
 }
 p=show({...m.home,detail:m.page});const head=p.all().find(n=>cls(n,'swhead')),need=p.all().find(n=>n.dataset.need);
 assert.equal(seen(head,p.all).faces[0],want.pageFace,name+': the page');assert.equal(!!need,!!want.pageSays,name+': the page says what it waits for');
 if(need){const s=seen(need,p.all);assert.equal(content(p.all(need).find(n=>cls(n,'wrap'))),want.pageSays,name+': the page');assert.equal(s.faces[0]||'',want.needFace||'',name+': the need beside a report');
  assert.equal(s.pill,want.item==='t/t'?'':want.action||'',name+': the page has the action, a resolution its form');}
 assert.equal(p.all().some(n=>n.tagName==='button'&&n.textContent==='Resolve'),want.action==='Resolve',name+': only a host resolves');
 assert.equal(p.all().some(n=>n.tagName==='pre'&&n.textContent===want.command),!!want.command,name+': the command that ends it');
}
