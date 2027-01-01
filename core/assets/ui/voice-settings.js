// Bind once per authenticated document. Opening a tab only refreshes its data.
export function setup({ $, api, click, submit, notify, fmtTime }) {
  const initialQuotaHint=$("quota-status").textContent;
  let voiceRevision=0;
  function resetVoiceCheck(){
   ++voiceRevision;
   $("quota-status").textContent=initialQuotaHint;
   $("gemini-text-models").replaceChildren();
  }
  function renderGeminiStatus(s){
   $("gemini-live-status").textContent=(s.ready?"Gemini Live настроен":"Gemini Live не настроен")+" · активный движок: "+s.active+" · модель "+s.model+", голос "+s.voice+".";
   for(const [id,value] of [["gemini-live-model",s.model],["gemini-text-model",s.text_model]]){
    const field=$(id);
    if(field.value===field.defaultValue)field.value=value||"";
    field.defaultValue=value||"";
   }
  }
  async function geminiLiveStatus(){
   const rev=voiceRevision,s=await api("/v1/voice/gemini/status");
   if(rev===voiceRevision)renderGeminiStatus(s);
  }
  click("gemini-status",geminiLiveStatus);
  click("gemini-catalog",async()=>{
   const rev=voiceRevision,models=await api("/v1/models?provider=gemini");
   if(rev!==voiceRevision)return;
   $("gemini-text-models").replaceChildren(...models.map(name=>new Option(name,name)));
   notify("Текстовых моделей в каталоге: "+models.length);
  });
  submit("gemini-model-form",async()=>{
   const live=$("gemini-live-model"),text=$("gemini-text-model");
   const body={live_model:live.value.trim(),text_model:text.value.trim()};
   if(!body.live_model&&!body.text_model)throw Error("Укажи название модели.");
   const s=await api("/v1/voice/models",{method:"PUT",body});
   resetVoiceCheck();
   for(const [field,key] of [[live,"live_model"],[text,"text_model"]]){
    if(field.value.trim()===body[key])field.value=s[key];
    field.defaultValue=s[key];
   }
   const overridden=(body.live_model&&body.live_model!==s.live_model)||(body.text_model&&body.text_model!==s.text_model);
   $("gemini-live-status").textContent="Действующие модели: "+s.live_model+" / "+s.text_model+".";
   notify(overridden?"Модели сохранены, но приоритет имеют переменные окружения Core.":"Модели сохранены: "+s.live_model+" / "+s.text_model);
  });
  async function refreshQuotas(){
   const rev=voiceRevision,out=$("quota-status");out.textContent="Проверяю подключение без отправки аудио…";
   try{
    const s=await api("/v1/voice/quota"),g=s.gemini||{},c=s.chatgpt_voice||{};
    if(rev!==voiceRevision)return;
    out.textContent="Gemini Live ("+(g.model||"—")+"): "+(g.message||"Нет данных.")+" ChatGPT Voice: "+(c.message||"Нет данных.")+" Проверено: "+fmtTime(s.checked_at);
   }catch(e){if(rev!==voiceRevision)return;out.textContent="Проверка не завершена.";throw e}
  }
  click("quota-check",refreshQuotas);
  submit("gemini-key-form",async()=>{
   const k=$("gemini-key").value.trim();
   if(k.length<10)throw Error("Вставь API-ключ Gemini");
   const s=await api("/v1/voice/gemini/key",{method:"PUT",body:{api_key:k}});
   $("gemini-key").value="";resetVoiceCheck();renderGeminiStatus(s);
   notify("Ключ Gemini сохранён на сервере.");
  });
  click("gemini-remove",async()=>{
   if(!confirm("Удалить ключ Gemini с сервера?"))return;
   const s=await api("/v1/voice/gemini/key",{method:"DELETE"});
   $("gemini-key").value="";resetVoiceCheck();renderGeminiStatus(s);
   notify("Ключ Gemini удалён.");
  });
  return geminiLiveStatus;
}
