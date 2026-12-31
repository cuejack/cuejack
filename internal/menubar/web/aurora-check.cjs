// The Aurora sits behind the opaque avatar. For the first live Aurora in each place on the page (an
// agent row, an orbit's center, a Connected row; a swarm row's caller is such a row), with each glow in turn (its class set on that node
// for the check, then put back): the avatar's inner 16 px square has the same pixels with and without the light,
// and the light or ring still shows around the avatar. Used by render.cjs and home-render.cjs; it leaves #main
// scrolled to the top and returns the places it checked.
const assert=require('node:assert/strict'),GLOWS=['working','needs-you','idle','calm'];
module.exports=async function auroraBehind(page,where,need){
 const frames=()=>page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));
 const places=await page.evaluate(G=>{const seen=new Map();[...document.querySelectorAll('.aurora')].forEach((n,i)=>{
  if(!G.some(c=>n.classList.contains(c))||n.closest('.stale')||n.classList.contains('still'))return;
  const at=n.parentElement.classList.contains('orbit')?'orbit':n.closest('.connected')?'connected':'row';if(!seen.has(at))seen.set(at,i);});return [...seen];},GLOWS);
 for(const k of need)assert.ok(places.some(([x])=>x===k),where+': the page has a live Aurora in a '+k+': '+JSON.stringify(places));
 const hide=on=>page.evaluate(on=>{let s=document.getElementById('no-aurora');if(on&&!s){s=document.createElement('style');s.id='no-aurora';s.textContent='.aurora::before{visibility:hidden!important}';document.head.append(s);}if(!on&&s)s.remove();},on);
 for(const [at,i] of places){const n=page.locator('.aurora').nth(i);await n.scrollIntoViewIfNeeded();
  const was=await n.evaluate(n=>n.className);
  for(const g of GLOWS){await n.evaluate((n,[G,g])=>{n.classList.remove(...G,'away');n.classList.add(g);},[GLOWS,g]);
   const r=await n.evaluate(n=>{const a=n.firstElementChild.getBoundingClientRect();return {x:a.x+a.width/2,y:a.y+a.height/2,w:a.width};});
   const inner={x:r.x-8,y:r.y-8,width:16,height:16},outer={x:r.x-18,y:r.y-18,width:36,height:36},shot=clip=>page.screenshot({clip,animations:'disabled'});
   await frames();const li=await shot(inner),lo=await shot(outer);await hide(true);await frames();const di=await shot(inner),dO=await shot(outer);await hide(false);
   assert.equal(r.w,24,`${where} ${at}/${g}: a 24 px avatar`);
   assert.ok(li.equals(di),`${where} ${at}/${g}: the light does not cover the avatar`);
   assert.ok(!lo.equals(dO),`${where} ${at}/${g}: the light shows around the avatar`);}
  await n.evaluate((n,c)=>{n.className=c;},was);}
 await page.evaluate(()=>document.getElementById('main').scrollTop=0);await frames();
 return places.map(([k])=>k);
};
