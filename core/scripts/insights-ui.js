"use strict";
// Invoked by TestInsightsAndScenariosBrowser. Disposable Core and a
// new Chrome profile. The helper is deliberately unusable with a remote URL.
const {spawn}=require("node:child_process");
const fs=require("node:fs"),path=require("node:path");
const [base,profile]=process.argv.slice(2);
if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(base)||!profile||fs.readdirSync(profile).length) throw Error("isolated fixture required");
const chrome=spawn("/usr/bin/google-chrome",["--headless=new","--remote-debugging-port=0","--user-data-dir="+profile,
 "--disable-background-networking","--disable-sync","--disable-extensions","--no-first-run","--no-default-browser-check","about:blank"],{stdio:"ignore"});
const requests=[],errors=[],pending=new Map();
let ws,seq=0;
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
async function waitFor(fn,step){
 const end=Date.now()+5000;
 while(Date.now()<end){if(await fn())return;await delay(40)}
 throw Error("timeout: "+step);
}
function cdp(method,params={}){
 return new Promise((resolve,reject)=>{
  const id=++seq,timer=setTimeout(()=>{pending.delete(id);reject(Error(method+" timeout"))},6000);
  pending.set(id,m=>{clearTimeout(timer);m.error?reject(Error(method+" failed")):resolve(m.result)});
  ws.send(JSON.stringify({id,method,params}));
 });
}
async function run(expression){
 const v=await cdp("Runtime.evaluate",{expression,returnByValue:true,awaitPromise:true});
 if(v.exceptionDetails)throw Error("UI evaluation failed");
 return v.result.value;
}
const expect=(expr,step)=>waitFor(()=>run(expr),step);
const check=(ok,message)=>{if(!ok)throw Error(message)};
(async()=>{
 const file=path.join(profile,"DevToolsActivePort");
 await waitFor(()=>fs.existsSync(file),"Chrome");
 const port=fs.readFileSync(file,"utf8").split("\n")[0];
 const pages=await (await fetch("http://127.0.0.1:"+port+"/json/list")).json();
 ws=new WebSocket(pages.find(x=>x.type==="page").webSocketDebuggerUrl);
 await new Promise((resolve,reject)=>{ws.onopen=resolve;ws.onerror=reject});
 ws.onmessage=e=>{
  const m=JSON.parse(e.data);
  if(m.id){pending.get(m.id)?.(m);pending.delete(m.id);return}
  if(m.method==="Runtime.exceptionThrown")errors.push("script error");
  if(m.method==="Network.requestWillBeSent"){
   const u=new URL(m.params.request.url);
   if(u.origin===base)requests.push(u.pathname);
   else if(u.protocol==="http:"||u.protocol==="https:")errors.push("external HTTP");
  }
 };
 for(const name of ["Runtime","Network","Page"])await cdp(name+".enable");
 await cdp("Emulation.setDeviceMetricsOverride",{width:360,height:800,mobile:true,deviceScaleFactor:1});

 await cdp("Page.addScriptToEvaluateOnNewDocument",{source:`
  const nativeTimeout=window.setTimeout.bind(window);
  window.setTimeout=(fn,ms,...a)=>nativeTimeout(fn,ms===30000?130:ms,...a);
  window.el=id=>document.getElementById(id);
  window.confirm=()=>true;
 `});
 const go=async id=>{
  await run("location.hash="+JSON.stringify(id));
  await expect("!el('"+id+"').hidden && !el('"+id+"').inert",id);
 };
 const fits=async label=>check(await run("document.documentElement.scrollWidth<=innerWidth"),"mobile overflow in "+label);
 await cdp("Page.navigate",{url:base+"/ui/#voice"});
 await expect("!!el('auth-token')","login");
 await run("el('auth-token').value='a'.repeat(64);el('auth-form').requestSubmit()");
 await expect("el('usage-rows').textContent.includes('987') && el('usage-rows').textContent.includes('Остаток не сообщён')","automatic usage");
 await waitFor(()=>requests.filter(p=>p==="/v1/usage").length>=2,"refresh");
 check(!requests.includes("/v1/voice/quota"),"unrequested provider probe");
 await fits("voice");
 await go("logging");
 await expect("el('diagnostics-charts').querySelectorAll('svg').length===6 && el('diagnostics-rows').textContent.includes('ошибок: 5')","charts");
 const reads=requests.filter(p=>p==="/v1/usage").length;
 await delay(310);
 check(requests.filter(p=>p==="/v1/usage").length===reads,"unmounted tab keeps polling");
 await fits("logging");
 await go("components");
 await expect("el('comp-airplay-vol').value==='0'","AirPlay volume");
 await run("el('comp-airplay-delay').value='0';el('components-form').requestSubmit()");
 await expect("el('notice').textContent.includes('компонентов сохранены') && el('comp-airplay-delay').value==='0'","AirPlay settings");
 await fits("components");
 await go("scenarios");
 await expect("!el('rule-fields').disabled","rules loaded");
 await run("el('rule-when').value='проверка';el('rule-kind').value='note';el('rule-kind').dispatchEvent(new Event('change'));el('rule-text').value='Проверка';el('rule-form').requestSubmit()");
 await expect("el('rule-list').textContent.includes('Джарвис проверка')","scenario saved");
 await fits("scenarios");
 await run("Array.from(el('rule-list').querySelectorAll('button')).find(b=>b.textContent==='Проверить').click()");
 await expect("el('rule-info').textContent.includes('ещё не выполнено')","dry run");
 await run("Array.from(el('rule-list').querySelectorAll('button')).find(b=>b.textContent==='Запустить').click()");
 await expect("el('rule-info').textContent.includes('Запись добавлена')","run");
 await run("el('rule-when').value='черновик';el('rule-when').dispatchEvent(new Event('input',{bubbles:true}))");
 await go("overview");
 await go("scenarios");
 await delay(120);
 check(await run("el('rule-when').value==='черновик'"),"draft lost");
 check(requests.filter(p=>p==="/v1/commands").length===2,"duplicate execution");
 check(!errors.length,errors.join(", "));
})().catch(err=>{console.error(err.message);process.exitCode=1}).finally(async()=>{
 ws?.close();
 chrome.kill("SIGTERM");
 if(chrome.exitCode===null&&chrome.signalCode===null)await Promise.race([new Promise(resolve=>chrome.once("exit",resolve)),delay(700)]);
});
