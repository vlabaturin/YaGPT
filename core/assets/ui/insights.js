// No provider calls, remote scripts, arbitrary HTML or durable browser state.
const format = new Intl.NumberFormat("ru-RU", {maximumFractionDigits: 2});
const n = v => format.format(v);

function usage(data, { $, record, fmtTime }) {
  const providers = [
    ["gemini", "Gemini · текст и Live"],
    ["chatgpt", "ChatGPT · текст"],
    ["openai_realtime", "OpenAI Realtime · API"]
  ];
  $("usage-rows").replaceChildren(...providers.map(([key, title]) => {
    const s = data[key] || {};
    const parts = [s.reports ? "Получено отчётов: " + n(s.reports) + " · последний " + fmtTime(s.last_at) : "Провайдер ещё не передавал расход"];
    parts.push(Number.isSafeInteger(s.remaining_tokens)
      ? "Остаток в окне: " + n(s.remaining_tokens) + " на " + fmtTime(s.observed_at)
      : "Остаток не сообщён");
    if (s.rate_limits) parts.push("Ограничений: " + n(s.rate_limits) + " · последнее " + fmtTime(s.limited_at));
    const label = s.reports ? n(s.total_tokens) + " ток." : "нет данных";
    return record(title + " — " + label, parts.join(". "));
  }));
}

function plot(node, label, unit, data, warn = false) {
  const values = data.filter(Number.isFinite);
  const el = node("figure", null, "insight-plot");
  el.append(node("figcaption", label));
  if (!values.length) {
    el.append(node("span", "Пока нет измерений", "hint"));
    return el;
  }
  const last = values.at(-1), peak = Math.max(...values);
  el.append(node("b", n(last) + unit));
  const svg = tag => document.createElementNS("http://www.w3.org/2000/svg", tag);
  const root = svg("svg");
  root.setAttribute("viewBox", "0 0 300 60");
  root.setAttribute("preserveAspectRatio", "none");
  root.setAttribute("role", "img");
  root.setAttribute("aria-label", label + ": " + values.map(n).join("; ") + unit);
  const line = svg("polyline");
  const x = i => values.length === 1 ? 150 : 4 + 292 * i / (values.length - 1);
  const y = v => 55 - 50 * v / (peak || 1);
  line.setAttribute("points", values.map((v, i) => x(i) + "," + y(v)).join(" "));
  line.setAttribute("vector-effect", "non-scaling-stroke");
  root.append(line);
  const dot = svg("circle");
  dot.setAttribute("cx", x(values.length - 1));
  dot.setAttribute("cy", y(last));
  dot.setAttribute("r", "3");
  root.append(dot);
  if (warn && peak) el.classList.add("warn");
  el.append(root, node("small", "Макс. " + n(peak) + unit + " · измерений: " + values.length));
  return el;
}

function diagnostics(data, { $, node, record, fmtTime }) {
  const samples = data.samples || [], events = data.events || {}, requests = data.requests || [];
  const values = (field, scale = 1) => samples.filter(s => Number.isFinite(s[field])).map(s => s[field] / scale);
  const failure = r => ["timeout", "error"].includes(r.status);
  const wake = data.wake;
  $("diagnostics-charts").replaceChildren(
    plot(node, "Первый фрагмент · Core", " мс", data.core_first_ms || []),
    plot(node, "Первый фрагмент · станция", " мс", values("first_pcm_ms")),
    plot(node, "Сеть · запрос и ответ", " мс", values("rtt_ms")),
    plot(node, "Нагрузка · LA 1 мин", "", values("load1_milli", 1000)),
    plot(node, "Память клиента", " МиБ", values("rss_kib", 1024)),
    plot(node, "Сбои ответов · 1 = ошибка", "", requests.map(r => +failure(r)), true)
  );
  const summary = kind => "Успешно: " + n(events[kind + ".ok"] || 0) +
    " · ошибок: " + n(events[kind + ".error"] || 0) + " · тайм-аутов: " + n(events[kind + ".timeout"] || 0);
  const rows = [
    record("Голосовые запросы с запуска Core", summary("turn")),
    record("Текстовые запросы с запуска Core", summary("model"))
  ];
  if (wake) {
    rows.push(
      record("Активации с запуска клиента", "Без вопроса: " + n(wake.no_question) + " · отброшено: " + n(wake.filtered) + " · ошибок распознавания: " + n(wake.recognizer_failed)),
      record("Результаты", "Локальных команд: " + n(wake.command) + " · ответов: " + n(wake.played) + " · прервано: " + n(wake.interrupted) + " · сбоев: " + n(wake.turn_failed))
    );
  } else rows.push(record("Активации", "Счётчики пока не получены от клиента."));
  if (samples.length) rows.push(record("Последний снимок станции", fmtTime(samples.at(-1).at)));
  $("diagnostics-rows").replaceChildren(...rows);
}

export function render(section, data, ui) {
  if (section === "usage") usage(data, ui);
  else diagnostics(data, ui);
  ui.$(section + "-info").textContent = "Обновлено " + ui.fmtTime(new Date()) + " · каждые 30 с на открытой вкладке";
}
