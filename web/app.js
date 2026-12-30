"use strict";

const $ = selector => document.querySelector(selector);
const all = selector => document.querySelectorAll(selector);
const summaryLabels = {
  no_data: "Sin servicios activos",
  operational: "Todo en funcionamiento",
  partial_outage: "Interrupción parcial",
  major_outage: "Interrupción general",
};
const dateFormat = new Intl.DateTimeFormat("es-MX", {
  timeZone: "America/Mexico_City", hourCycle: "h23",
  day: "numeric", month: "short", hour: "2-digit", minute: "2-digit",
});
const date = value => dateFormat.format(new Date(value));
const ms = value => value > 0 ? Math.round(value) + " ms" : "—";
const percent = value => value == null ? "—" : value.toFixed(2) + "%";
const alias = site => site.nodeAlias || "Sin asignar";
const stateLabel = state => state === "up" ? "Disponible" : "Con falla";
const normalize = text => text.normalize("NFD").replace(/\p{Diacritic}/gu, "").toLowerCase();
const svgNS = "http://www.w3.org/2000/svg";
const collapsed = new Set();
const detail = $("#detail");
let snapshot, loadError, siteSlug;
let period = "day", eventLimit = 10;

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function svg(tag, attributes) {
  const node = document.createElementNS(svgNS, tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  return node;
}

function icon(id) {
  const node = svg("svg", { "aria-hidden": true });
  node.append(svg("use", { href: "#" + id }));
  return node;
}

function duration(seconds) {
  const minutes = Math.floor(seconds / 60);
  if (minutes < 1) return seconds + " s";
  if (minutes < 60) return minutes + " min";
  if (minutes < 1440) return Math.floor(minutes / 60) + " h " + minutes % 60 + " min";
  return Math.floor(minutes / 1440) + " d " + Math.floor(minutes % 1440 / 60) + " h";
}

function setTheme(theme) {
  const dark = theme === "dark";
  document.documentElement.dataset.theme = theme;
  const button = $("#theme");
  button.title = dark ? "Usar tema claro" : "Usar tema oscuro";
  button.setAttribute("aria-label", button.title);
  button.replaceChildren(icon(dark ? "sun" : "moon"));
}

let initialTheme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
try { initialTheme = localStorage.getItem("theme") || initialTheme; } catch { /* Almacenamiento restringido. */ }
setTheme(initialTheme);
$("#theme").onclick = () => {
  const theme = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
  setTheme(theme);
  try { localStorage.setItem("theme", theme); } catch { /* Se conserva durante la visita. */ }
};

function notices() {
  const messages = [];
  if (loadError) messages.push(snapshot
    ? "No se pudo actualizar el monitor. Se conserva la última consulta."
    : "No hay datos disponibles. Reintenta la consulta con el botón de actualizar.");
  if (snapshot) {
    const age = (Date.now() - Date.parse(snapshot.updatedAt)) / 60000;
    if (age > 10) messages.push("Datos desactualizados. Último sondeo hace " + Math.floor(age) + " minutos.");
    if (snapshot.catalogStale) messages.push("No se pudo leer el catálogo. Se usa su última versión disponible.");
  }
  $("#notice").hidden = messages.length === 0;
  const text = messages.join(" ");
  if ($("#notice").textContent !== text) $("#notice").textContent = text;
}

function fillOptions(select, label, values) {
  const selected = select.value;
  const options = [...new Set(values)].sort((a, b) => a.localeCompare(b, "es", { numeric: true }));
  select.replaceChildren(new Option(label, ""), ...options.map(value => new Option(value, value)));
  if (options.includes(selected)) select.value = selected;
}

function renderSummary() {
  const { sites, updatedAt, status, mode } = snapshot;
  const up = sites.filter(site => site.status === "up").length;
  $("#updated").textContent = "Actualizado el " + date(updatedAt) + " CDMX";
  $("#pilot").hidden = mode !== "pilot";
  $("#headline").textContent = summaryLabels[status];
  $("#summary").dataset.state = sites.length ? status : "";
  $(".health use").setAttribute("href", !sites.length ? "#pulse" : status === "operational" ? "#check" : "#warning");
  $("#available").textContent = up;
  $("#unavailable").textContent = sites.length - up;
  $("#unavailable").classList.toggle("zero", sites.length === up);
  $("#total").textContent = sites.length;
  $("#totals").hidden = false;
  $("#strip").replaceChildren(...sites.map(site => {
    const tick = element("span", null, site.status === "down" ? "bad" : "");
    tick.title = site.name + " · " + stateLabel(site.status);
    return tick;
  }));
  fillOptions($("#group"), "Grupo", sites.map(site => site.group));
  fillOptions($("#node"), "Nodo", sites.map(alias));
}

function line(values, width, height) {
  const step = width / Math.max(1, values.length - 1);
  const min = Math.min(...values), max = Math.max(...values);
  const xy = values.map((value, index) => [
    index * step,
    min === max ? height / 2 : height - 3 - (value - min) * (height - 6) / (max - min),
  ]);
  const path = xy.map(([x, y], i) => (i ? "L" : "M") + x.toFixed(2) + " " + y.toFixed(2)).join("");
  return { xy, path };
}

function serviceRow(site) {
  const row = $("#row").content.firstElementChild.cloneNode(true);
  const name = row.querySelector(".name");
  name.textContent = site.name;
  name.dataset.site = site.slug;
  name.setAttribute("aria-label", "Ver detalles de " + site.name);
  const node = row.querySelector(".alias");
  node.querySelector("span").textContent = alias(site);
  node.dataset.node = alias(site);
  node.title = "Filtrar por nodo · " + alias(site);
  node.setAttribute("aria-label", node.title);
  const day = site.windows?.day;
  const path = row.querySelector(".latency path");
  const measurements = day?.points?.map(p => p[1]).filter(value => value > 0) || [];
  if (measurements.length > 1) path.setAttribute("d", line(measurements, 56, 20).path);
  else path.parentElement.remove();
  const latency = row.querySelector(".latency span");
  latency.textContent = site.httpCode ? ms(site.responseTime) : "Sin respuesta";
  latency.parentElement.classList.toggle("no-response", !site.httpCode);
  const uptime = row.querySelector(".uptime");
  uptime.textContent = percent(day?.uptime);
  uptime.title = "Disponibilidad en 24 h";
  const state = row.querySelector(".state");
  state.classList.toggle("down", site.status === "down");
  state.textContent = stateLabel(site.status);
  return row;
}

function groupSection(name, sites) {
  const section = element("div", null, "group");
  const title = element("button", null, "group-title");
  const up = sites.filter(site => site.status === "up").length;
  title.append(icon("chevron"), name, element("span", up + " de " + sites.length + " disponibles"));
  const rows = element("div");
  rows.append(...sites.map(serviceRow));
  function display() {
    rows.hidden = collapsed.has(name);
    title.setAttribute("aria-expanded", String(!rows.hidden));
  }
  title.dataset.group = name;
  title.onclick = () => {
    if (collapsed.has(name)) collapsed.delete(name); else collapsed.add(name);
    display();
    updateCollapse();
  };
  display();
  section.append(title, rows);
  return section;
}

function updateCollapse() {
  const button = $("#collapse");
  button.hidden = !$(".group-title");
  const expand = !$('.group-title[aria-expanded="true"]');
  button.textContent = expand ? "Expandir todos" : "Contraer todos";
  button.onclick = () => {
    all(".group-title").forEach(title => {
      if (expand) collapsed.delete(title.dataset.group); else collapsed.add(title.dataset.group);
    });
    renderGroups();
  };
}

function renderGroups() {
  if (!snapshot) return;
  const query = normalize($("#query").value.trim());
  const group = $("#group").value, node = $("#node").value, status = $("#status").value;
  const matching = snapshot.sites.filter(site =>
    (!group || site.group === group) && (!node || alias(site) === node) &&
    (!status || site.status === status) && (normalize(site.name).includes(query) || site.slug.includes(query)));
  const groups = new Map();
  for (const site of matching) {
    if (!groups.has(site.group)) groups.set(site.group, []);
    groups.get(site.group).push(site);
  }
  all("select").forEach(select => select.classList.toggle("selected", Boolean(select.value)));
  $("#count").textContent = matching.length;
  $("#clear").hidden = !(query || group || node || status);
  $("#empty").hidden = matching.length > 0;
  $("#groups").replaceChildren(...Array.from(groups, ([name, sites]) => groupSection(name, sites)));
  updateCollapse();
}

function filter() {
  collapsed.clear();
  renderGroups();
}

$("#query").oninput = filter;
all("select").forEach(select => { select.onchange = filter; });
$("#clear").onclick = () => {
  all("select, #query").forEach(control => { control.value = ""; });
  filter();
  $("#query").focus();
};

function renderEvents() {
  const events = snapshot.events || [];
  const items = events.slice(0, eventLimit).map(event => {
    const recovered = event.status === "up";
    const item = element("li", null, "event " + event.status);
    const name = element("button", event.name);
    name.dataset.site = event.slug;
    name.setAttribute("aria-haspopup", "dialog");
    const info = recovered
      ? "Recuperado" + (event.durationSeconds != null ? " tras " + duration(event.durationSeconds) : "")
      : "Caída · " + (event.httpCode ? "HTTP " + event.httpCode : "Sin respuesta");
    const when = element("time", date(event.at));
    when.dateTime = event.at;
    item.append(icon(event.status), name, element("span", info), when);
    return item;
  });
  $("#events").replaceChildren(...items);
  $("#more").hidden = eventLimit >= events.length;
  $("#quiet").hidden = events.length > 0;
}

$("#more").onclick = () => {
  eventLimit += 10;
  renderEvents();
};

all("nav button").forEach(button => {
  button.onclick = () => {
    all("nav button").forEach(tab => tab.setAttribute("aria-pressed", String(tab === button)));
    $("#results").classList.toggle("show-events", button.dataset.view === "timeline");
  };
});

// La curva y su control de teclado comparten el mismo índice de muestra.
function chart(title, average, points, dimension, format) {
  const figure = element("figure");
  const legend = element("figcaption", null, "legend");
  legend.append(title, element("span", format(average)));
  figure.append(legend);
  if (!points?.length) {
    figure.append(element("p", "Sin mediciones en este periodo.", "no-points"));
    return figure;
  }
  const width = 540, height = 90;
  const spanDate = value => new Intl.DateTimeFormat("es-MX", {
    timeZone: "America/Mexico_City", month: "short", day: "numeric", year: "numeric",
  }).format(value * 1000);
  if (points.length > 1) {
    const values = points.map(point => point[dimension]);
    const scale = element("p", null, "scale");
    scale.append(
      element("span", "Mín. " + format(Math.min(...values)) + " · Máx. " + format(Math.max(...values))),
      element("span", "Desde el " + spanDate(points[0][0])),
    );
    figure.append(scale);
  }
  const { path, xy } = line(points.map(p => p[dimension]), width, height);
  const graph = svg("svg", { viewBox: "0 0 540 90", preserveAspectRatio: "none", "aria-hidden": true });
  const area = path + " L540 90 L0 90 Z";
  if (points.length > 1) {
    graph.append(svg("path", { d: area, fill: "currentColor", opacity: ".08", stroke: "none" }), svg("path", { d: path }));
  }
  const cursor = element("i");
  const tooltip = element("output");
  const plot = element("div", null, "plot");
  plot.append(graph, cursor);
  const range = element("input");
  range.type = "range";
  range.min = 0;
  range.max = points.length - 1;
  range.setAttribute("aria-label", title + " por intervalo");
  function highlight(index) {
    const [x, y] = xy[index];
    const point = points[index];
    cursor.style.left = points.length === 1 ? "50%" : x / width * 100 + "%";
    cursor.style.top = y / height * 100 + "%";
    range.value = index;
    tooltip.textContent = date(point[0] * 1000) + " · " + format(point[dimension]);
    range.setAttribute("aria-valuetext", tooltip.textContent);
  }
  if (points.length > 1) {
    plot.append(range);
    range.oninput = () => highlight(Number(range.value));
    range.onpointermove = e => {
      if (e.pointerType !== "mouse" || e.buttons) return;
      const fraction = Math.max(0, Math.min(1, e.offsetX / range.clientWidth));
      highlight(Math.round(fraction * (points.length - 1)));
    };
  }
  highlight(points.length - 1);
  figure.append(plot, tooltip);
  return figure;
}

let clearCopyFeedback;
function copyButton(code, label) {
  const button = element("button", null, "copy");
  button.type = "button";
  button.title = label;
  button.setAttribute("aria-label", label);
  const feedback = element("span", null, "copy-feedback");
  feedback.setAttribute("role", "status");
  const glyph = icon("copy");
  button.append(glyph, feedback);
  button.onclick = async () => {
    let copied = false;
    try {
      await navigator.clipboard.writeText(code.textContent);
      copied = true;
    } catch {
      // Deja el texto seleccionado si el navegador bloquea el portapapeles.
      const range = document.createRange();
      range.selectNodeContents(code);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
    }
    clearCopyFeedback?.();
    if (copied) glyph.querySelector("use").setAttribute("href", "#check");
    feedback.textContent = copied ? "Copiado" : "Copia el texto seleccionado";
    const timer = setTimeout(() => clearCopyFeedback?.(), 2200);
    clearCopyFeedback = () => {
      clearTimeout(timer);
      glyph.querySelector("use").setAttribute("href", "#copy");
      feedback.textContent = "";
      clearCopyFeedback = null;
    };
  };
  return button;
}

function prepareCommands(slug) {
  const panel = $("#site-commands");
  panel.open = false;
  // Sigue la regla de internal/endpoints/site.go antes de interpolar el ID.
  const valid = slug.length <= 120 && /^[a-z0-9]+(-[a-z0-9]+)*$/.test(slug);
  $("#site-id").hidden = panel.hidden = !valid;
  if (!valid) return;
  const code = $("#site-slug");
  code.textContent = slug;
  $("#copy-slug")?.remove();
  const copy = copyButton(code, "Copiar identificador");
  copy.id = "copy-slug";
  code.after(copy);

  const toggles = [
    ["Desactivar monitoreo", "disable"],
    ["Reactivar monitoreo", "enable"],
  ];
  if (!snapshot.sites.some(site => site.slug === slug)) toggles.reverse();
  const commands = [
    ...toggles,
    ["Cambiar nombre", "update", '--name "Nuevo nombre"'],
    ["Cambiar grupo", "update", '--group "Nuevo grupo"'],
    ["Cambiar alias del nodo", "update", "--node-alias nodo-01"],
    ["Ajustar tiempo de espera e intentos", "update", "--timeout-seconds 30", "--max-attempts 3"],
  ];
  $("#command-list").replaceChildren(...commands.map(([label, action, ...options]) => {
    const row = element("div", null, "command");
    const command = element("code", "./monitor sites " + action);
    for (const arg of [slug, ...options]) command.append(" ", element("span", arg));
    row.append(element("span", label), command, copyButton(command, "Copiar comando para " + label.toLowerCase()));
    return row;
  }));
}

function renderDetail() {
  const site = snapshot.sites.find(item => item.slug === siteSlug);
  all("#detail .details, #detail .periods, #charts, #detail .hint").forEach(node => { node.hidden = !site; });
  if (!site) {
    const event = snapshot.events?.find(item => item.slug === siteSlug);
    if (!event) return detail.close();
    $("#site-name").textContent = event.name;
    $("#site-group").textContent = "Fuera del monitoreo";
    $("#checked").textContent = "Último evento registrado · " +
      (event.status === "up" ? "Recuperación" : "Caída") + " el " + date(event.at) + " CDMX";
    return;
  }
  $("#site-name").textContent = site.name;
  $("#site-group").textContent = site.group + " · " + alias(site);
  $("#site-state").textContent = stateLabel(site.status);
  $("#site-state").classList.toggle("down", site.status === "down");
  $("#site-code").textContent = site.httpCode ? "HTTP " + site.httpCode : "Sin respuesta";
  $("#site-latency").textContent = site.httpCode ? ms(site.responseTime) : "";
  const since = site.downSince ? " · Caída desde el " + date(site.downSince) : "";
  $("#checked").textContent = "Último sondeo el " + date(site.checkedAt) + since;
  all("[data-window]").forEach(button => button.setAttribute("aria-pressed", String(button.dataset.window === period)));
  const metrics = site.windows?.[period];
  $("#charts").replaceChildren(
    chart("Latencia media", metrics?.responseTime, metrics?.points?.filter(p => p[1] > 0), 1, ms),
    chart("Disponibilidad", metrics?.uptime, metrics?.points, 2, percent),
  );
}

$("#results").addEventListener("click", e => {
  const button = e.target.closest("button");
  if (!button) return;
  if (button.dataset.node) {
    $("#node").value = button.dataset.node;
    filter();
    $("#node").focus();
  } else if (button.dataset.site) {
    siteSlug = button.dataset.site;
    period = "day";
    prepareCommands(siteSlug);
    renderDetail();
    detail.showModal();
    detail.scrollTop = 0;
  }
});
$("#dismiss").onclick = () => detail.close();
detail.onclick = event => {
  if (event.target !== detail) return;
  const rect = detail.getBoundingClientRect();
  if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) {
    detail.close();
  }
};
all("[data-window]").forEach(button => {
  button.onclick = () => {
    period = button.dataset.window;
    renderDetail();
  };
});

function display(data) {
  // Conserva el filtro, los grupos abiertos y el foco tras una actualización.
  const focused = document.activeElement;
  const focusIndex = [...all("#charts input")].indexOf(focused);
  snapshot = data;
  $("#results").hidden = false;
  renderSummary();
  renderGroups();
  renderEvents();
  if (detail.open) renderDetail();
  if (focusIndex >= 0) all("#charts input")[focusIndex]?.focus({ preventScroll: true });
  else if (!focused.isConnected) {
    const key = ["site", "group", "node"].find(name => focused.dataset[name]);
    if (key) {
      const replacement = [...all("[data-" + key + "]")].find(button => button.dataset[key] === focused.dataset[key]);
      replacement?.focus({ preventScroll: true });
    }
  }
}

async function refresh() {
  const button = $("#reload");
  if (button.disabled) return;
  button.disabled = true;
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 15000);
  try {
    const response = await fetch("/status.json", { signal: controller.signal, cache: "no-cache" });
    if (!response.ok) throw new Error("HTTP " + response.status);
    const data = await response.json();
    if (!Array.isArray(data.sites) || !Number.isFinite(Date.parse(data.updatedAt)) ||
        !Object.hasOwn(summaryLabels, data.status)) throw new Error("Respuesta de estado inválida");
    if (!snapshot || Date.parse(data.updatedAt) > Date.parse(snapshot.updatedAt)) display(data);
    loadError = false;
  } catch {
    loadError = true;
    if (!snapshot) $("#headline").textContent = "Estado desconocido";
  } finally {
    clearTimeout(timeout);
    button.disabled = false;
    notices();
  }
}

$("#reload").onclick = refresh;
refresh();
setInterval(refresh, 60000);
setInterval(notices, 10000);
