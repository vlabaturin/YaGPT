// Bind once per authenticated document. Opening a tab only refreshes its data.
export function setup({ $, api, click, submit, notify, fmtTime }) {
   async function loadLogging(){
    const level=$("log-level"),status=$("logging-status");
    const station=$("station-log-level"),save=$("save-log-level");
    level.disabled=station.disabled=save.disabled=true;status.textContent="Загружаю уровень…";
    try{
     const d=await api("/v1/logging");
     level.value=d.level;station.value=d.station_level||"";
     level.disabled=save.disabled=false;station.disabled=typeof d.station_level!=="string";
     status.textContent="Core: "+d.level+" · станция: "+(d.station_level||"локально");
    }catch(e){status.textContent="Не удалось загрузить уровень.";throw e}
   }
   submit("logging-form",async()=>{
    const level=$("log-level");
    if(level.disabled)return;
    const body={level:level.value},station=$("station-log-level");
    if(!station.disabled)body.station_level=station.value;
    const d=await api("/v1/logging",{method:"PUT",body});
    level.value=d.level;station.value=d.station_level||"";
    $("logging-status").textContent="Сохранено: Core "+d.level+" · станция: "+(d.station_level||"локально");
    notify("Уровень логирования: "+d.level);
   });
  return loadLogging;
}
