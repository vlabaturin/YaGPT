// No callable paths from rule data. Execution always goes through Core.
export function setup({ $, api, click, submit, notify, button, record, zone }) {
  const path = "/v1/jarvis/scenarios";
  let book = null, editing = -1, pending = false, dirty = false;
  const fields = $("rule-fields");
  const kind = $("rule-kind");
  const names = Object.fromEntries([...kind.options].map(o => [o.value, o.textContent]));
  const dayNames = Object.fromEntries([...$("rule-days").options].map(o => [o.value, o.textContent]));
  function adjust() {
    const timer = kind.value === "timer", ha = kind.value === "ha";
    for (const [id, active] of Object.entries({ text: !ha, seconds: timer, entity: ha, action: ha })) {
      $("rule-" + id + "-row").hidden = !active;
      $("rule-" + id).disabled = !active;
      $("rule-" + id).required = active;
    }
    $("rule-text-label").textContent = timer ? "Название таймера" : "Текст";
    $("rule-text").maxLength = timer ? 120 : kind.value === "announce" ? 300 : 240;
    $("rule-action-hint").textContent = ha ? "При запуске Core проверит разрешённую пару объект / действие." :
      kind.value === "announce" ? "Нужен подключённый TTS. Озвучка может расходовать токены." : "";
  }
  function edit(i) {
    if (pending || (dirty && !confirm("Отменить несохранённые изменения?"))) return;
    editing = i;
    const r = book?.rules[i], c = r?.if, a = r?.then;
    $("rule-title").textContent = r ? "Изменить сценарий" : "Новый сценарий";
    $("rule-when").value = r?.when || "";
    $("rule-days").value = c?.days || "daily";
    $("rule-zone").value = c?.timezone || zone();
    $("rule-from").value = c?.from || "";
    $("rule-until").value = c?.until || "";
    kind.value = a?.kind || "timer";
    $("rule-text").value = a?.text || "";
    $("rule-seconds").value = a?.seconds || 180;
    $("rule-entity").value = a?.entity_id || "";
    $("rule-action").value = a?.action || "turn_on";
    $("rule-enabled").checked = r?.enabled ?? true;
    $("rule-device").checked = r?.allow_device ?? false;
    dirty = false;
    adjust();
  }
  const action = r => names[r.then.kind] + " · " +
    (r.then.kind === "ha" ? r.then.entity_id + " / " + r.then.action :
      (r.then.seconds ? r.then.seconds + " с · " : "") + r.then.text);
  async function check(r, execute) {
    if (pending) return;
    if (execute && !confirm("Выполнить «" + action(r) + "» сейчас, если условия подходят?")) return;
    const result = await api("/v1/commands", { method: "POST",
      body: { text: "Джарвис " + r.when, execute, scenario_revision: book.revision } });
    $("rule-info").textContent = result.text;
  }
  function render() {
    const items = book.rules.map((r, i) => {
      const c = r.if;
      const note = [dayNames[c.days], c.from ? c.from + "–" + c.until : "любое время", c.timezone,
        action(r), r.allow_device ? "панель и станция" : "только панель"].join(" · ");
      const buttons = [button("Изменить", () => { edit(i); $("rule-when").focus(); })];
      if (r.enabled) buttons.push(button("Проверить", () => check(r, false)), button("Запустить", () => check(r, true)));
      buttons.push(button("Удалить", async () => {
        if (pending || !confirm("Удалить сценарий «" + r.when + "»?" + (dirty ? " Черновик будет потерян." : ""))) return;
        await update(book.rules.filter((_, n) => n !== i));
      }));
      return record("Джарвис " + r.when + (r.enabled ? "" : " · выключен"), note, buttons);
    });
    $("rule-list").replaceChildren(...items);
    $("rule-info").textContent = items.length ? "Сценариев: " + items.length + " из 24. «Проверить» не выполняет действие." : "Сценариев пока нет.";
  }
  async function sync(request) {
    if (pending) return;
    pending = true;
    fields.disabled = true;
    $("rule-list").inert = true;
    try {
      book = await request();
      dirty = false;
      render();
    } finally {
      pending = false;
      fields.disabled = !book;
      $("rule-list").inert = false;
    }
    edit(-1);
  }
  const load = () => sync(() => api(path));
  async function update(rules) {
    await sync(() => api(path, { method: "PUT", body: { rules, revision: book.revision } }));
    notify("Сценарии сохранены.");
  }
  kind.onchange = adjust;
  $("rule-form").oninput = () => { dirty = true; };
  click("rule-new", () => edit(-1));
  click("rule-reload", () => { if (!dirty || confirm("Загрузить с сервера без сохранения черновика?")) return load(); });
  submit("rule-form", async () => {
    if (!book || pending) return;
    const condition = { days: $("rule-days").value, timezone: $("rule-zone").value.trim(),
      from: $("rule-from").value, until: $("rule-until").value };
    if (!!condition.from !== !!condition.until || (condition.from && condition.from === condition.until))
      throw Error("Укажите две разные границы времени или оставьте обе пустыми.");
    const then = { kind: kind.value };
    if (then.kind === "ha") {
      then.entity_id = $("rule-entity").value.trim();
      then.action = $("rule-action").value;
    } else then.text = $("rule-text").value.trim();
    if (then.kind === "timer") then.seconds = Number($("rule-seconds").value);
    const rules = book.rules.slice();
    rules[editing === -1 ? rules.length : editing] = { when: $("rule-when").value.trim(),
      enabled: $("rule-enabled").checked, allow_device: $("rule-device").checked, if: condition, then };
    await update(rules);
  });
  return () => { if (!dirty) return load(); };
}
