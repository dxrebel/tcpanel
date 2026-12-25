"use strict";
// Transcode Panel. Plain JS, no build step. All text goes through textContent.
let csrf = "", timer = null, CFG = null;
const $ = (id) => document.getElementById(id);
// replaceChildren that skips null / false (used for optional parts)
const _rc = Element.prototype.replaceChildren;
Element.prototype.replaceChildren = function (...k) { return _rc.apply(this, k.flat(9).filter((x) => x !== null && x !== undefined && x !== false)); };
const plural = (n, w) => `${n} ${w}${n === 1 ? "" : "s"}`;

// ------------------------------------------------------------------ helpers
async function api(path, opts = {}) {
  opts.headers = Object.assign({}, opts.headers || {});
  if (!(opts.body instanceof FormData)) opts.headers["Content-Type"] = "application/json";
  if (opts.method && opts.method !== "GET") opts.headers["X-CSRF-Token"] = csrf;
  const r = await fetch(path, opts);
  if (r.status === 401 && path !== "/api/login") { showLogin(); throw new Error("Please log in again"); }
  const text = await r.text();
  if (!r.ok) throw new Error(text.trim() || r.statusText);
  return text ? JSON.parse(text) : {};
}
const post = (p, body, method = "POST") => api(p, {method, body: body instanceof FormData ? body : JSON.stringify(body)});

function h(tag, attrs, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (k === "value") e.value = v;
    else if (k === "checked") e.checked = !!v;
    else e.setAttribute(k, v === true ? "" : v);
  }
  for (const k of kids.flat(9)) if (k !== null && k !== undefined && k !== false) e.append(k instanceof Node ? k : document.createTextNode(String(k)));
  return e;
}
function toast(msg, bad = false) {
  const t = $("toast"); t.textContent = msg; t.className = "toast" + (bad ? " bad" : "");
  clearTimeout(toast.t); toast.t = setTimeout(() => t.classList.add("hidden"), bad ? 7000 : 3000);
}
function dialog(title, body) {
  $("dlgTitle").textContent = title; $("dlgBody").replaceChildren(body); $("dlg").showModal();
}
$("dlgClose").addEventListener("click", () => $("dlg").close());
const mbps = (v) => (v >= 1000 ? (v / 1000).toFixed(1) + " Gbps" : (v || 0).toFixed(v < 10 ? 1 : 0) + " Mbps");
const tm = (iso) => new Date(iso).toLocaleTimeString([], {hour: "2-digit", minute: "2-digit"});
const gpuShort = (n) => (n || "").replace(/^NVIDIA\s+/, "").replace(/^GeForce\s+/, "");
function gpuArch(n) {
  if (/10[5-8]0/.test(n)) return "Pascal"; if (/16[56]0|20[6-8]0|TITAN RTX/.test(n)) return "Turing";
  if (/30[5-9]0/.test(n)) return "Ampere"; if (/40[6-9]0/.test(n)) return "Ada"; if (/50[6-9]0/.test(n)) return "Blackwell"; return "NVIDIA";
}
function select(opts, value, onchange, attrs = {}) {
  const opt = ([v, l]) => h("option", {value: v, selected: String(v) === String(value)}, l);
  return h("select", Object.assign({onchange: (e) => onchange(e.target.value)}, attrs),
    opts.map((o) => o[0] === "group" ? h("optgroup", {label: o[1]}, o[2].map(opt)) : opt(o)));
}
function chips(opts, isOn, onclick) {
  return h("div", {class: "chips"}, opts.map(([v, l]) => h("button", {type: "button", class: "chip" + (isOn(v) ? " on" : ""), onclick: () => onclick(v)}, l)));
}
function field(label, input, hint) { return h("label", {}, label, input, hint ? h("span", {class: "small mute"}, hint) : null); }
function num(v, set, attrs = {}) { return h("input", Object.assign({type: "number", value: v ?? "", oninput: (e) => set(e.target.value === "" ? 0 : Number(e.target.value))}, attrs)); }
function txt(v, set, attrs = {}) { return h("input", Object.assign({value: v ?? "", oninput: (e) => set(e.target.value)}, attrs)); }
function toggle(on, set) { return h("button", {type: "button", class: "toggle" + (on ? " on" : ""), onclick: () => set(!on)}, on ? "On" : "Off"); }

// ------------------------------------------------------------------ login / shell
function showLogin() { clearInterval(timer); $("app").classList.add("hidden"); $("login").classList.remove("hidden"); }
function showApp(user) { $("whoami").textContent = user || "admin"; $("login").classList.add("hidden"); $("app").classList.remove("hidden"); route(); }
$("loginForm").addEventListener("submit", async (e) => {
  e.preventDefault(); $("loginErr").textContent = "";
  try { const r = await post("/api/login", {username: $("lu").value, password: $("lp").value}); csrf = r.csrf; $("lp").value = ""; showApp(r.user); }
  catch (err) { $("loginErr").textContent = err.message; }
});
$("logout").addEventListener("click", async () => { try { await post("/api/logout", {}); } catch {} showLogin(); });
$("menuBtn").addEventListener("click", () => document.querySelector(".side").classList.toggle("open"));
window.addEventListener("hashchange", route);

async function loadCfg() { CFG = await api("/api/config"); return CFG; }

// ------------------------------------------------------------------ menu (XAccel style groups)
const ICON = {
  system: "M3 11l9-7 9 7v9a1 1 0 0 1-1 1h-5v-6h-6v6H4a1 1 0 0 1-1-1z",
  server: "M4 4h16v6H4zM4 14h16v6H4zM7 7h.01M7 17h.01",
  stream: "M4 6h16M4 12h16M4 18h10",
  profile: "M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM3 12h2M19 12h2M12 3v2M12 19v2",
  dvb: "M4 20a16 16 0 0 1 16-16M4 13a9 9 0 0 1 9-9M5 19h.01",
  cam: "M12 3a7 7 0 0 0-7 7c0 5 7 11 7 11s7-6 7-11a7 7 0 0 0-7-7zM12 10h.01",
  vod: "M3 5h18v14H3zM7 5v14M17 5v14M3 12h18",
  proxy: "M12 3v6M5 21v-6h14v6M12 9l-7 6M12 9l7 6",
  category: "M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z",
  nginx: "M5 7h14M5 12h14M5 17h9",
  file: "M6 3h8l4 4v14H6zM14 3v4h4",
  user: "M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4 21a8 8 0 0 1 16 0",
  bouquet: "M5 6h14M5 12h14M5 18h14M3 6h.01M3 12h.01M3 18h.01",
  package: "M3 8l9-5 9 5v8l-9 5-9-5zM3 8l9 5 9-5M12 13v8",
  account: "M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM6 21v-2a6 6 0 0 1 12 0v2M17 8l2 2 3-3",
  tools: "M14 7l3-3 3 3-3 3M3 21l9-9M12 12l2-2",
  settings: "M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM4 12h2M18 12h2M12 4v2M12 18v2M6.3 6.3l1.4 1.4M16.3 16.3l1.4 1.4M6.3 17.7l1.4-1.4M16.3 7.7l1.4-1.4",
};
const MENU = [
  ["system", "SYSTEM", [["dashboard", "Dashboard"], ["logs", "Logs and events"], ["updates", "Updates, diagnostics"]]],
  ["server", "SERVER", [["network", "Network cards"], ["settings", "Ports and API token"]]],
  ["stream", "STREAM", [["streams", "Streams"], ["stream/new", "Add stream"], ["split", "Split input (MPTS)"]]],
  ["profile", "PROFILE", [["profiles", "Profiles, logos, audio"]]],
  ["dvb", "DVB", [["dvb", "DVB tuners"], ["dvb/new", "Add adapter"]]],
  ["vod", "VOD", [["planned/vod", "Movies and series"]]],
  ["proxy", "PROXY", [["planned/proxy", "Proxy and edge servers"]]],
  ["category", "CATEGORY", [["categories", "Categories"]]],
  ["nginx", "NGINX", [["planned/nginx", "Web server and SSL"]]],
  ["file", "FILE", [["planned/file", "Files and recordings"]]],
  ["user", "USER", [["planned/user", "Subscribers"]]],
  ["bouquet", "BOUQUET", [["bouquets", "Bouquets"]]],
  ["package", "PACKAGE", [["planned/package", "Packages"]]],
  ["account", "ACCOUNT", [["settings", "Login and password"]]],
  ["tools", "TOOLS", [["split", "Scan an input"], ["updates", "Diagnostics report"]]],
  ["settings", "SETTINGS", [["settings", "Panel settings"]]],
];
const PLANNED = {
  dvb: ["DVB tuners", "Read channels straight from DVB-S/S2/T/C tuner cards in the server (frequency, symbol rate, polarisation), scan transponders and send each channel to the transcoder."],
  vod: ["Movies and series", "Upload or watch-folder for movie and series files, metadata from TMDB, transcode to HLS once, and give them to subscribers."],
  proxy: ["Proxy and edge servers", "Separate stream servers (load balancers) that pull channels from this transcoder and serve viewers, so the main panel and the origin are never exposed. Server IPs can be changed."],
  nginx: ["Web server and SSL", "Nginx in front of the panel and the stream outputs: HTTPS certificates (Let's Encrypt), domains, rate limits and caching for HLS."],
  file: ["Files and recordings", "Browse recordings (record-to-file outputs) and timeshift, download, delete, and catch-up for subscribers."],
  user: ["Subscribers", "Lines/users with username and password, expiry, max connections, allowed IPs/countries, and their M3U and Xtream-codes logins."],
  package: ["Packages", "Packages of bouquets with price and duration that resellers or the shop can sell to subscribers."],
};
let navOpen = null;
function renderNav(route) {
  const cur = route || "dashboard";
  const active = MENU.find(([, , items]) => items.some(([r]) => r === cur || (cur.startsWith("stream/") && r === "streams" && cur !== "stream/new")));
  if (navOpen === null) navOpen = new Set(active ? [active[0]] : ["system"]);
  if (active) navOpen.add(active[0]);
  const icon = (k) => { const ns = "http://www.w3.org/2000/svg"; const svg = document.createElementNS(ns, "svg"); svg.setAttribute("viewBox", "0 0 24 24"); svg.setAttribute("class", "ico");
    const p = document.createElementNS(ns, "path"); p.setAttribute("d", ICON[k] || ICON.stream); svg.append(p); return svg; };
  $("nav").replaceChildren(...MENU.map(([k, label, items]) => {
    const open = navOpen.has(k), planned = items.every(([r]) => r.startsWith("planned/"));
    return h("div", {class: "grp" + (open ? " open" : "") + (active && active[0] === k ? " act" : "")},
      h("button", {type: "button", class: "grph", onclick: () => { open ? navOpen.delete(k) : navOpen.add(k); renderNav(cur); }}, icon(k), h("span", {}, label), planned ? h("em", {}, "soon") : null, h("b", {}, open ? "▾" : "▸")),
      open ? h("div", {class: "grpi"}, items.map(([r, l]) => h("a", {href: "#/" + r, class: r === cur ? "on" : ""}, l))) : null);
  }));
}

function route() {
  clearInterval(timer);
  document.querySelector(".side").classList.remove("open");
  const raw = (location.hash || "#/dashboard").slice(2);
  const [path, query] = raw.split("?");
  const parts = path.split("/");
  const params = new URLSearchParams(query || "");
  const r = parts[0] || "dashboard";
  renderNav(path || "dashboard");
  const v = $("view"); v.replaceChildren(h("div", {class: "empty"}, "Loading..."));
  const pages = {dashboard: () => pageDashboard(false), streams: () => pageDashboard(true), stream: () => pageEditor(parts[1]),
    profiles: pageProfiles, profile: () => pageProfileEditor(parts[1]), split: () => pageSplit(params), dvb: () => (parts[2] === "scan" ? pageDVBScan(parts[1]) : pageDVB(parts[1])), network: pageNetwork, logs: () => pageLogs(params), settings: pageSettings, updates: pageUpdates,
    categories: pageCategories, bouquets: pageBouquets, planned: () => pagePlanned(parts[1])};
  (pages[r] || pages.dashboard)().catch((e) => v.replaceChildren(h("div", {class: "errbox"}, e.message)));
}

// ------------------------------------------------------------------ labels
const MODES = {copy: ["Copy", ""], audio: ["Video copy + audio", "blue"], transcode: ["GPU transcode", "green"], transcode_logo: ["GPU + logo", "purple"]};
function effective(s) {
  const p = s.custom || (CFG.profiles || []).find((x) => x.id === s.profile_id) || {};
  return Object.assign({}, p, {mode: s.mode || p.mode || "copy", overlay: s.overlay || p.overlay});
}
function outputSummary(s) {
  const p = effective(s);
  if (p.mode === "copy") return "Source, as is";
  if (p.mode === "audio") return "Source video, " + ((p.audio || [])[0]?.codec || "aac").replace("libmp3lame", "mp3").toUpperCase();
  return (p.video || []).map((v) => (v.height ? v.height + "p" : "source")).join(", ");
}
function stateInfo(st) {
  return {running: ["Live", "live"], restarting: ["Restarting", "warn"], error: ["Error", "bad"], starting: ["Starting", "warn"], stopped: ["Stopped", ""]}[st] || [st, ""];
}

// ------------------------------------------------------------------ dashboard + streams
async function pageDashboard(full) {
  await loadCfg();
  let filter = "all", search = "";
  const v = $("view");
  const statsBox = h("div", {class: "row"}), gpuBox = h("div", {class: "row"}), tbody = h("tbody"), filtersBox = h("div", {class: "filters"});
  const cpuBox = h("div");
  const outBox = h("div", {class: "list"}), evBox = h("div", {class: "events"}), sub = h("div", {class: "mute small"}), banner = h("div");
  const open = pageDashboard.open || (pageDashboard.open = new Set());
  v.replaceChildren(
    h("div", {class: "head"}, h("div", {}, h("h1", {}, full ? "Streams" : "Dashboard"), sub),
      h("div", {class: "actions"},
        h("button", {class: "btn", onclick: async () => { if (confirm("Restart every running channel?")) { await post("/api/restart-all", {}); toast("Restarting all channels"); } }}, "Restart all"),
        h("a", {class: "btn primary", href: "#/stream/new"}, "Add stream"))),
    banner, full ? null : statsBox, full ? null : cpuBox, full ? null : gpuBox,
    h("section", {class: "card cardtable"},
      h("div", {class: "thead"}, h("div", {class: "row", style: "align-items:center;gap:14px"}, h("h2", {}, "Streams"), filtersBox),
        h("input", {placeholder: "Search channels", style: "max-width:260px", oninput: (e) => { search = e.target.value.toLowerCase(); draw(); }})),
      h("div", {class: "tablewrap"}, h("table", {class: "t", style: "min-width:1250px"},
        h("thead", {}, h("tr", {}, ["", "Channel", "Input", "Mode", "GPU", "Output", "CPU", "Bitrate in / out", "Uptime", "Speed", "Status", "Action"].map((x) => h("th", {}, x)))), tbody))),
    full ? null : h("div", {class: "row"},
      h("section", {class: "card", style: "flex:1 1 420px"}, h("h2", {}, "Output cards"), outBox),
      h("section", {class: "card", style: "flex:1 1 420px"}, h("h2", {}, "Recent events"), evBox)));
  let D = null;
  function draw() {
    if (!D) return;
    const byId = Object.fromEntries((CFG.streams || []).map((s) => [s.id, s]));
    const rows = D.streams.map((st) => ({st, s: byId[st.id] || {}}));
    const cnt = {all: rows.length, live: rows.filter((r) => r.st.state === "running").length,
      warn: rows.filter((r) => ["restarting", "error", "starting"].includes(r.st.state)).length, stopped: rows.filter((r) => r.st.state === "stopped").length};
    filtersBox.replaceChildren(...[["all", "All", ""], ["live", "Live", "g"], ["warn", "Warning", "y"], ["stopped", "Stopped", ""]].map(([k, l, c]) =>
      h("button", {class: (filter === k ? "on " : "") + c, onclick: () => { filter = k; draw(); }}, `${l} ${cnt[k]}`)));
    const shown = rows.filter(({st, s}) => (filter === "all" || (filter === "live" && st.state === "running") || (filter === "stopped" && st.state === "stopped") ||
      (filter === "warn" && ["restarting", "error", "starting"].includes(st.state))) && (!search || (s.name + " " + (s.category || "") + " " + (s.sources || []).join(" ")).toLowerCase().includes(search)));
    tbody.replaceChildren(...(shown.length ? shown.flatMap(({st, s}) => {
      const p = effective(s); const [ml, mc] = MODES[p.mode] || [p.mode, ""]; const [sl, sc] = stateInfo(st.state);
      const g = (D.gpus || []).find((x) => x.index === st.gpu);
      const noGpu = ["copy", "audio"].includes(p.mode);
      const gpuTxt = st.state === "stopped" ? (noGpu ? "None" : "-") : (st.gpu < 0 ? (noGpu ? "None" : "CPU") : gpuShort(g ? g.name : "GPU " + st.gpu));
      const run = st.state === "running";
      const isOpen = open.has(st.id);
      const tr = h("tr", {class: "clickrow" + (isOpen ? " opened" : ""), onclick: (e) => { if (e.target.closest("a,button")) return; isOpen ? open.delete(st.id) : open.add(st.id); draw(); }},
        h("td", {class: "mute"}, isOpen ? "▾" : "▸"),
        h("td", {style: "min-width:180px"}, h("div", {style: "font-weight:500;color:#fff"}, s.name || st.name), h("div", {class: "sub"}, s.category || (s.program ? "Program " + s.program : ""))),
        h("td", {class: "mono small", style: "max-width:230px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap", title: (s.sources || [])[st.source_index || 0]}, (s.sources || [])[st.source_index || 0] || ""),
        h("td", {}, h("span", {class: "pill " + mc}, ml)),
        h("td", {}, gpuTxt), h("td", {}, outputSummary(s)),
        h("td", {title: run ? cpuTitle(st.cpu_pct, D) : ""}, run ? st.cpu_pct.toFixed(1) + "%" : "-", run ? h("div", {class: "sub"}, "of 1 thread") : null),
        h("td", {style: "white-space:nowrap", title: "In = bitrate coming from the source. Out = bitrate this channel sends (measured on HTTP-TS)."},
          run ? h("div", {}, h("span", {class: "mute small"}, "in "), st.in_kbps ? kbps(st.in_kbps) : "-") : "-",
          run ? h("div", {}, h("span", {class: "mute small"}, "out "), st.out_kbps ? kbps(st.out_kbps) : "-") : null),
        h("td", {class: "mono small"}, run ? uptime(st.since) : "-"),
        h("td", {style: run && st.speed && st.speed < 0.95 ? "color:#fcd34d" : ""}, run ? `${(st.speed || 0).toFixed(2)}x` : "-"),
        h("td", {}, h("span", {class: "pill " + sc, title: st.last_error || ""}, sl)),
        h("td", {}, h("div", {class: "row", style: "gap:6px;flex-wrap:nowrap"},
          h("a", {href: "#/stream/" + st.id}, "Edit"),
          st.state === "stopped" ? h("button", {class: "btn small", onclick: () => act(st.id, "start")}, "Start") : h("button", {class: "btn small danger", onclick: () => act(st.id, "stop")}, "Stop"),
          h("button", {class: "btn small", onclick: () => act(st.id, "restart")}, "Restart"),
          h("a", {class: "btn small", href: "#/logs?stream=" + st.id}, "Log"),
          h("button", {class: "btn small danger", onclick: () => delStream(st)}, "Delete"))));
      return isOpen ? [tr, h("tr", {class: "detailrow"}, h("td", {colspan: 12}, details(st, s, p, D)))] : [tr];
    }) : [h("tr", {}, h("td", {colspan: 12, class: "empty"}, rows.length ? "No channel matches." : "No channels yet. Use Add stream or Split input."))]));
  }
  async function act(id, a) { try { await post(`/api/streams/${id}/${a}`, {}); } catch (e) { toast(e.message, true); } setTimeout(refresh, 700); }
  async function delStream(st) { if (!confirm(`Delete channel "${st.name}"? This cannot be undone.`)) return; try { await post(`/api/streams/${st.id}`, {}, "DELETE"); toast("Deleted " + st.name); } catch (e) { toast(e.message, true); } refresh(); }
  async function refresh() {
    try { D = await api("/api/dashboard"); } catch { return; }
    $("ver").textContent = D.version ? "tcpanel " + D.version : "";
    sub.textContent = `${location.hostname} · ${(D.gpus || []).length} GPUs · ${D.configured} streams configured`;
    banner.replaceChildren(D.ffmpeg && D.ffmpeg.problem ? h("div", {class: "errbox"}, h("b", {}, "FFmpeg: "), D.ffmpeg.problem) : null);
    statsBox.replaceChildren(
      stat("Live streams", D.live, `of ${D.configured} configured`), stat("Input traffic", mbps(D.input_mbps), D.roles_set ? "input cards" : "all cards"),
      stat("Output traffic", mbps(D.output_mbps), D.roles_set ? "output cards" : "all cards"),
      stat("Alerts", D.alerts, D.alerts ? `${D.alerts} channel(s) restarting or failing` : "all good"));
    if (D.cpu) cpuBox.replaceChildren(cpuCard(D.cpu));
    gpuBox.replaceChildren(...((D.gpus || []).length ? D.gpus.map((g) => {
      const mem = Math.round((100 * g.mem_used_mb) / Math.max(1, g.mem_total_mb));
      return h("section", {class: "card gpu"},
        h("div", {class: "gpuhead"}, h("div", {}, h("h2", {}, `GPU ${g.index} · ${gpuShort(g.name)}`), h("div", {class: "small mute"}, `${gpuArch(g.name)} · ${Math.round(g.mem_total_mb / 1024)} GB`)),
          h("span", {class: "pill"}, `${D.assigned[g.index] || 0} streams assigned`)),
        meter("Video encoder (NVENC)", g.encoder_util + "%", g.encoder_util, "var(--green)"),
        meter("GPU core", g.gpu_util + "%", g.gpu_util, "var(--blue)"),
        meter("Video memory", `${(g.mem_used_mb / 1024).toFixed(1)} of ${Math.round(g.mem_total_mb / 1024)} GB`, mem, "var(--purple)"),
        h("div", {class: "small mute"}, "Temperature ", h("b", {style: "color:#fff"}, g.temp_c + " °C"), "    Encoder sessions ", h("b", {style: "color:#fff"}, g.encoder_sessions)));
    }) : [h("section", {class: "card", style: "flex:1"}, h("div", {class: "mute"}, "No NVIDIA GPU found (nvidia-smi)."))]));
    const outs = (D.cards || []).filter((c) => (D.roles_set ? c.role === "output" : c.ipv4));
    outBox.replaceChildren(...(outs.length ? outs.map((c) => h("div", {},
      h("div", {}, h("div", {style: "color:#fff;font-weight:500"}, `${c.name} · ${c.ipv4 || "no IP"}`), h("div", {class: "small mute"}, (c.label || (c.role ? c.role : "role not set")) + ` · out ${mbps(c.tx_mbps)} · in ${mbps(c.rx_mbps)}`)),
      h("span", {class: "pill " + (c.up ? "live" : "")}, c.up ? "Up" : "Down"))) : [h("div", {class: "mute"}, "Set card roles on the Network cards page.")]));
    evBox.replaceChildren(...((D.events || []).length ? D.events.map((e) => h("div", {class: e.bad ? "bad" : ""}, h("time", {}, tm(e.time)), h("span", {}, e.text))) : [h("div", {class: "mute"}, "Nothing yet.")]));
    draw();
  }
  await refresh(); timer = setInterval(refresh, 5000);
}
const kbps = (k) => (k >= 1000 ? (k / 1000).toFixed(1) + " Mbps" : Math.round(k) + " kbps");
function uptime(iso) {
  let t = Math.max(0, Math.floor((Date.now() - new Date(iso)) / 1000)); const d = Math.floor(t / 86400); t %= 86400;
  const p2 = (n) => String(n).padStart(2, "0");
  return (d ? d + "d " : "") + `${p2(Math.floor(t / 3600))}:${p2(Math.floor((t % 3600) / 60))}:${p2(t % 60)}`;
}
function copyBtn(text) {
  return h("button", {class: "copy", title: "Copy", onclick: async (e) => {
    e.stopPropagation();
    try { await navigator.clipboard.writeText(text); } catch { const ta = h("textarea", {}, text); document.body.append(ta); ta.select(); document.execCommand("copy"); ta.remove(); }
    toast("Copied");
  }}, "⧉");
}
// streamBase: viewer address of a channel; nic = card IP the output is tied to
function streamBase(id, nic, listen) {
  const [host0, port] = (listen || (typeof CFG !== "undefined" && CFG && CFG.stream_listen) || "").split(/:(?=\d+$)/);
  const host = nic || (!host0 || host0 === "0.0.0.0" || host0 === "127.0.0.1" ? location.hostname : host0);
  return `http://${host}${port && port !== "80" ? ":" + port : ""}/stream/${id}`;
}
// sourceKey mirrors the server: for UDP/RTP only address:port count
function sourceKey(src) {
  let u = String(src || "").trim().toLowerCase();
  if (!u.includes("://") && /^[\d.]+:\d+$/.test(u)) u = "udp://" + u;
  const m = u.match(/^(udp|rtp):\/\/([^?]*)/);
  if (!m) return u;
  let rest = m[2]; const at = rest.indexOf("@"); if (at >= 0) rest = rest.slice(at + 1);
  return "udp://" + rest;
}
function outputURLs(s, D) {
  const httpOut = (s.outputs || []).find((o) => ["http_ts", "hls", "hls_fmp4", "dash", "mss", "jpeg"].includes(o.type));
  let base = streamBase(s.id, httpOut && httpOut.nic, D.stream_listen);
  const p = effective(s); const vids = (p.video || []);
  const vname = (o) => (["transcode", "transcode_logo"].includes(p.mode) && vids.length > 1 ? (o.variant < 0 ? " (all variants)" : ` (${vids[o.variant]?.height}p)`) : "");
  const list = [];
  for (const o of s.outputs || []) {
    base = streamBase(s.id, o.nic && o.type !== "udp" ? o.nic : (httpOut && httpOut.nic), D.stream_listen);
    if (o.type === "hls") list.push(["HLS" + vname(o), base + "/index.m3u8"]);
    else if (o.type === "hls_fmp4") list.push(["HLS fMP4" + vname(o), base + "/fmp4/index.m3u8"]);
    else if (o.type === "dash") list.push(["DASH" + vname(o), base + "/dash/manifest.mpd"]);
    else if (o.type === "mss") list.push(["MSS" + vname(o), base + "/mss/Manifest"]);
    else if (o.type === "jpeg") list.push(["JPEG", base + "/preview.jpg"]);
    else if (o.type === "http_ts") {
      if (o.variant < 0 && vids.length > 1 && ["transcode", "transcode_logo"].includes(p.mode)) vids.forEach((v, i) => list.push([`HTTP-TS (${v.height}p)`, i === 0 ? base + "/index.ts" : `${base}/${i}/index.ts`]));
      else list.push(["HTTP-TS" + vname(o), o.variant > 0 ? `${base}/${o.variant}/index.ts` : base + "/index.ts"]);
    } else if (o.type === "file") list.push(["Recording", "/var/lib/tcpanel/rec/" + s.id + "/"]);
    else list.push([o.type.toUpperCase() + vname(o) + (o.nic ? " via " + o.nic : ""), o.url || ""]);
  }
  list.push(["Player", base + "/embed.html"]);
  return list;
}
function details(st, s, p, D) {
  const run = st.state === "running";
  const ln = (...k) => h("div", {class: "dl"}, ...k);
  const left = [
    ln(`CPU Usage: ${run ? st.cpu_pct.toFixed(1) : "0.0"}% of one thread` + (run && D.cpu && D.cpu.threads ? `  (${(st.cpu_pct / D.cpu.threads).toFixed(2)}% of all ${D.cpu.threads} threads)` : "")), ln(`System Memory Usage: ${run ? Math.round(st.mem_mb) : 0} MiB`), ln(`Input bitrate (from the source): ${run && st.in_kbps ? kbps(st.in_kbps) : "-"}`), h("div", {class: "gap"}),
    ...(s.sources || []).map((u, i) => ln(`Input #${i + 1}: `, h("span", {class: "url"}, u), copyBtn(u),
      run && (st.source_index || 0) === i ? h("span", {class: "ok", title: "This input is in use"}, " ✓") : (i > 0 ? h("span", {class: "mute"}, " backup") : null))),
    s.program ? ln(`Program: ${s.program}`) : null,
    ...(st.input_info || []).map((x) => ln(x)),
    run && !(st.input_info || []).length ? ln(h("span", {class: "mute"}, "Reading input details...")) : null,
  ];
  const gpuLine = st.gpu >= 0 && run ? `GPU ${st.gpu} Usage: DEC ${st.gpu_dec}%  SM ${st.gpu_sm}%  ENC ${st.gpu_enc}%   (decode on ${st.decode === "gpu" ? "GPU" : "CPU"})` : `GPU Usage: ${["copy", "audio"].includes(p.mode) ? "not needed (copy)" : run ? "none, runs on CPU" : "-"}`;
  const right = [
    ln(gpuLine), ln(`Graphics Memory Usage: ${run ? st.gpu_mem_mb : 0} MiB`), ln(`Output bitrate: ${run && st.out_kbps ? kbps(st.out_kbps) : "-"}${st.out_measured === "http_ts" ? " (measured on HTTP-TS)" : st.out_measured === "files" ? " (HLS/DASH files written)" : ""}`),
    targetLine(p) ? ln(h("span", {class: "mute"}, targetLine(p))) : null, h("div", {class: "gap"}),
    ...outputURLs(s, D).map(([label, u]) => ln(`${label}: `, h("span", {class: "url"}, u), u ? copyBtn(u) : null)),
    (st.output_info || []).length ? h("div", {class: "gap"}) : null,
    ...(st.output_info || []).map((x) => ln(x)),
  ];
  return h("div", {class: "dwrap"}, st.last_error && st.state !== "running" ? h("div", {class: "errbox", style: "margin-bottom:12px"}, st.last_error) : null,
    h("div", {class: "details"}, h("div", {}, left), h("div", {}, right)));
}
// targetLine explains what the profile should send, to compare with the measured output.
function targetLine(p) {
  if (!["transcode", "transcode_logo"].includes(p.mode) || !(p.video || []).length) return "";
  const a = (p.audio || [])[0]; const ak = a && a.codec !== "copy" ? a.bitrate_kbps || 0 : 0;
  const per = p.video.map((v) => `${v.height}p ${kbps(v.bitrate_kbps + ak)}`);
  const sum = p.video.reduce((t, v) => t + v.bitrate_kbps + ak, 0);
  return `Target: ${per.join(" + ")} (video + audio) = ${kbps(sum)}, plus about 5-8% MPEG-TS overhead`;
}
function cpuTitle(pct, D) {
  const t = D.cpu && D.cpu.threads;
  return `100% = one CPU thread fully busy (like top).` + (t ? ` This server has ${t} threads, so this is ${(pct / t).toFixed(2)}% of the whole CPU.` : "");
}
function sparkSVG(values, max, color) {
  const W = 600, H = 120, n = Math.max(values.length, 2);
  const pts = values.map((v, i) => [(i / (n - 1)) * W, H - (Math.min(max, v) / max) * (H - 6) - 3]);
  const line = pts.map((p, i) => (i ? "L" : "M") + p[0].toFixed(1) + " " + p[1].toFixed(1)).join(" ");
  const area = pts.length ? line + ` L ${pts[pts.length - 1][0].toFixed(1)} ${H} L 0 ${H} Z` : "";
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg"); svg.setAttribute("viewBox", `0 0 ${W} ${H}`); svg.setAttribute("preserveAspectRatio", "none"); svg.setAttribute("class", "spark");
  for (const y of [0.25, 0.5, 0.75]) { const l = document.createElementNS(ns, "line"); l.setAttribute("x1", 0); l.setAttribute("x2", W); l.setAttribute("y1", H * y); l.setAttribute("y2", H * y); l.setAttribute("class", "grid"); svg.append(l); }
  const a = document.createElementNS(ns, "path"); a.setAttribute("d", area); a.setAttribute("fill", color); a.setAttribute("fill-opacity", "0.15"); svg.append(a);
  const p = document.createElementNS(ns, "path"); p.setAttribute("d", line); p.setAttribute("fill", "none"); p.setAttribute("stroke", color); p.setAttribute("stroke-width", "2"); p.setAttribute("vector-effect", "non-scaling-stroke"); svg.append(p);
  return svg;
}
const threadColor = (i) => `hsl(${Math.round((i * 137.508) % 360)}, 75%, 62%)`;
// cpuWaves draws one coloured line per thread plus a thick white total line.
function cpuWaves(c) {
  const ns = "http://www.w3.org/2000/svg", W = 900, H = 200;
  const th = c.thread_history || [], tot = c.history || [];
  const n = Math.max(tot.length, 2);
  const path = (vals) => vals.map((v, i) => (i ? "L" : "M") + ((i / (n - 1)) * W).toFixed(1) + " " + (H - (Math.min(100, v) / 100) * (H - 8) - 4).toFixed(1)).join(" ");
  const svg = document.createElementNS(ns, "svg"); svg.setAttribute("viewBox", `0 0 ${W} ${H}`); svg.setAttribute("preserveAspectRatio", "none"); svg.setAttribute("class", "spark waves");
  for (const y of [0.25, 0.5, 0.75]) { const l = document.createElementNS(ns, "line"); l.setAttribute("x1", 0); l.setAttribute("x2", W); l.setAttribute("y1", H * y); l.setAttribute("y2", H * y); l.setAttribute("class", "grid"); svg.append(l); }
  th.forEach((vals, i) => {
    const p = document.createElementNS(ns, "path"); p.setAttribute("d", path(vals)); p.setAttribute("fill", "none"); p.setAttribute("stroke", threadColor(i));
    p.setAttribute("stroke-width", "1.2"); p.setAttribute("vector-effect", "non-scaling-stroke"); p.setAttribute("class", "tl"); p.dataset.t = i; svg.append(p);
  });
  const t = document.createElementNS(ns, "path"); t.setAttribute("d", path(tot)); t.setAttribute("fill", "none"); t.setAttribute("stroke", "#ffffff");
  t.setAttribute("stroke-width", "3"); t.setAttribute("vector-effect", "non-scaling-stroke"); t.setAttribute("class", "total"); svg.append(t);
  const focus = (i) => { svg.classList.toggle("focus", i !== null); svg.querySelectorAll(".tl").forEach((p) => p.classList.toggle("hl", String(i) === p.dataset.t)); };
  const legend = h("div", {class: "legend"}, h("span", {class: "lg total"}, h("i", {style: "background:#fff"}), `Total ${c.total_pct.toFixed(0)}%`),
    (c.per_thread || []).map((v, i) => h("span", {class: "lg", onmouseenter: () => focus(i), onmouseleave: () => focus(null), title: `Thread ${i}: ${v.toFixed(1)}%`},
      h("i", {style: `background:${threadColor(i)}`}), `T${i} ${v.toFixed(0)}%`)));
  return h("div", {class: "sect", style: "gap:10px"}, h("div", {class: "sparkwrap", style: "height:200px"}, svg, h("div", {class: "small mute sparklbl"}, "every thread, last 3 minutes (white = total)")),
    h("div", {class: "small mute"}, "Hover a thread to light up its line"), legend);
}
function cpuCard(c) {
  const col = (v) => (v >= 85 ? "#fca5a5" : v >= 60 ? "#fcd34d" : "#4ade80");
  return h("section", {class: "card sect"},
    h("div", {class: "gpuhead"}, h("div", {}, h("h2", {}, "CPU"), h("div", {class: "small mute"}, `${c.model || "CPU"} · ${c.sockets} socket${c.sockets === 1 ? "" : "s"} · ${c.cores} cores · ${c.threads} threads`)),
      h("div", {style: "text-align:right"}, h("div", {class: "v", style: `font:600 30px 'Space Grotesk',Inter;color:${col(c.total_pct)}`}, c.total_pct.toFixed(1) + "%"), h("div", {class: "small mute"}, "of all threads"))),
    cpuWaves(c),
    h("div", {}, h("div", {class: "small mute", style: "margin-bottom:6px"}, "Each thread (hover for the number)"),
      h("div", {class: "threads"}, (c.per_thread || []).map((v, i) => h("div", {class: "th", title: `thread ${i}: ${v.toFixed(0)}%`}, h("i", {style: `height:${Math.max(2, v)}%;background:${col(v)}`}))))),
    h("div", {class: "row small mute", style: "gap:24px"}, h("span", {}, `RAM ${(c.mem_used_mb / 1024).toFixed(1)} of ${(c.mem_total_mb / 1024).toFixed(0)} GB`), h("span", {}, `Load ${(c.load || []).join(" / ")}`),
      h("span", {}, "Stream CPU % = share of one thread (like top)")));
}
// countdown shows "Reading the input... N s" on el until stop() is called.
function countdown(el, secs, prefix = "Reading the input") {
  let left = secs; el.textContent = `${prefix}... ${left} s`;
  const t = setInterval(() => { left--; el.textContent = left > 0 ? `${prefix}... ${left} s` : `${prefix}... almost done`; }, 1000);
  return () => clearInterval(t);
}

// Astra-style per-channel output options and PMT detail (shared by Split and DVB scan)
const OUTS = [["udp", "UDP (unicast / multicast)"], ["http_ts", "HTTP-TS (/stream/<id>/index.ts)"], ["hls", "HLS (index.m3u8)"], ["http_ts+hls", "HTTP-TS + HLS"]];
function detailLines(p) {
  const out = [];
  out.push(`PNR ${p.program}` + (p.scrambled ? "  \u00b7  scrambled" : p.encrypted ? "  \u00b7  encrypted (CAS)" : "  \u00b7  free"));
  if (p.cas && p.cas.length) out.push("CAS: " + p.cas.map((x) => "0x" + x).join(", "));
  const pmt = p.pmt || {};
  (pmt.video || []).forEach((e) => out.push(`VPID ${e.pid}  ${e.codec}`));
  (pmt.audio || []).forEach((e) => out.push(`APID ${e.pid}  ${e.codec}${e.lang ? " " + e.lang : ""}`));
  (pmt.other || []).forEach((e) => out.push(`PID ${e.pid}  ${e.codec}${e.lang ? " " + e.lang : ""}`));
  return out;
}
const livePill = (p) => p.scrambled ? h("span", {class: "pill bad", title: "The packets are encrypted; the panel cannot play this channel"}, "Scrambled")
  : h("span", {class: "pill " + (p.live ? "live" : "bad")}, p.live ? "Live" : "Off (no data)");
const scanSummary = (r) => { const live = r.programs.filter((p) => p.live).length; return `${r.programs.length} channel${r.programs.length === 1 ? "" : "s"}: ${live} live, ${r.programs.length - live} off`; };
function stat(label, v, sub) { return h("div", {class: "card stat"}, h("div", {class: "small mute"}, label), h("div", {class: "v"}, v), h("div", {class: "small mute"}, sub)); }
function meter(label, right, pct, color) {
  return h("div", {}, h("div", {class: "meter"}, h("span", {}, label), h("span", {}, right)), h("div", {class: "bar"}, h("i", {style: `width:${Math.min(100, Math.max(0, pct))}%;background:${color}`})));
}

// ------------------------------------------------------------------ stream editor
const VARIANTS = {"1080p": [1920, 1080, 6000, 4000], "720p": [1280, 720, 3000, 2000], "480p": [854, 480, 1200, 800], "360p": [640, 360, 700, 500]};
const OUT_TYPES = [["udp", "MPEG-TS over UDP / multicast"], ["http_ts", "MPEG-TS over HTTP"], ["hls", "HLS"], ["hls_fmp4", "HLS fMP4 (M4S)"], ["dash", "DASH"],
  ["mss", "MSS (Smooth Streaming)"], ["srt", "SRT (caller)"], ["rtmp", "RTMP push"], ["rtsp", "RTSP push"], ["icecast", "SHOUTcast / Icecast"], ["jpeg", "JPEG preview"], ["file", "Record to file"]];
const NEEDS_URL = {udp: "udp://239.20.1.1:5000", srt: "srt://host:9000?mode=caller", rtmp: "rtmp://server/app/key", rtsp: "rtsp://127.0.0.1:8554/name", icecast: "icecast://source:pass@host:8000/mount"};
const INPUT_KINDS = {udp: "UDP", udp_multicast: "UDP multicast", rtp: "RTP", tcp: "TCP", http_ts: "HTTP (TS)", hls: "HLS (M3U8)", dash: "DASH (MPD)", rtmp: "RTMP", srt: "SRT", rtsp: "RTSP", rist: "RIST", file: "File on server", capture: "Capture card", http_unknown: "HTTP link, press Scan to check", unknown: "Not recognised"};

function newStream() {
  return {id: 0, name: "", category: "", enabled: true, sources: [""], input_nic: "", program: 0, format_flags: ["genpts", "discardcorrupt"], gpu: "auto",
    mode: "transcode", profile_id: 0, video_map: "", audio_map: "a:0", audio_track: 0, its_scale: 0, subtitle_map: "",
    custom: {name: "custom", mode: "transcode", speed: "low_latency", video: [{codec: "h264_nvenc", width: 1280, height: 720, rc: "cbr", bitrate_kbps: 3000}],
      keyframe_frames: 50, frame_rate: 0, deinterlace: true, audio: [{codec: "aac", bitrate_kbps: 128}], audio_channels: 2, audio_sample_rate: 48000, audio_volume: 1},
    overlay: null, outputs: [{type: "hls", variant: -1, seconds: 2, list: 5}], limits: {min_speed: 0.9, error_max: 0}};
}

async function pageEditor(idStr) {
  await loadCfg();
  const isNew = !idStr || idStr === "new";
  const orig = isNew ? null : CFG.streams.find((s) => String(s.id) === idStr);
  if (!isNew && !orig) throw new Error("Stream not found");
  const ed = JSON.parse(JSON.stringify(orig || newStream()));
  if (!ed.sources || !ed.sources.length) ed.sources = [""];
  if (!ed.mode) ed.mode = effective(ed).mode;
  if (!ed.custom && !CFG.profiles.find((p) => p.id === ed.profile_id)) ed.custom = newStream().custom;
  if (!ed.overlay_text && ed.custom && ed.custom.overlay_text) { ed.overlay_text = ed.custom.overlay_text; delete ed.custom.overlay_text; }
  const v = $("view");
  const left = h("div", {class: "col"});
  const stepsBox = h("ol", {class: "steps"}), cmdBox = h("pre", {class: "cmd"}, "..."), cmdNote = h("div", {class: "small mute"}), errBox = h("div");
  const kindPill = h("span", {class: "pill"}, "Waiting for an address");
  v.replaceChildren(
    h("div", {class: "head"}, h("div", {}, h("h1", {}, isNew ? "New stream" : ed.name), h("div", {class: "mute small"}, "Pick what should happen to this channel. The steps and the FFmpeg command on the right change as you choose.")),
      h("a", {href: "#/streams"}, "Back to streams")),
    h("div", {class: "editor"}, left,
      h("div", {class: "sticky"},
        h("section", {class: "card"}, h("h2", {}, "What will happen"), stepsBox),
        h("section", {class: "card"}, h("h2", {}, "FFmpeg command"), cmdBox, h("div", {style: "height:10px"}), errBox, cmdNote,
          h("p", {class: "small mute"}, "The agent runs this as a list of arguments, never as a shell line, so a bad name or URL cannot run other commands.")))));
  let pt = null;
  function schedulePreview() { clearTimeout(pt); pt = setTimeout(preview, 350); }
  async function preview() {
    try {
      const r = await post("/api/preview", ed);
      kindPill.textContent = ed.sources[0] ? INPUT_KINDS[r.kind] || r.kind : "Waiting for an address";
      kindPill.className = "pill " + (ed.sources[0] ? (r.kind === "unknown" ? "warn" : "live") : "");
      stepsBox.replaceChildren(...(r.steps || []).map((s, i) => h("li", {}, h("span", {class: "n"}, i + 1), h("span", {class: "tx"}, s.text), s.tag ? h("span", {class: "tag" + (s.tag === "CPU" ? " cpu" : "")}, s.tag) : null)));
      cmdBox.textContent = r.preview ? r.preview.replace(/ -(?=(i|filter_complex|map|c:v:0|c:a:0|f) )/g, " \\\n  -") : "-";
      errBox.replaceChildren(r.error ? h("div", {class: "errbox"}, r.error) : "");
      const g = (CFG.gpus || []).find((x) => x.index === r.gpu);
      cmdNote.textContent = r.preview ? (r.gpu >= 0 ? `Runs on GPU ${r.gpu} (${gpuShort(g?.name)}) right now.` : "Runs without GPU (copy or CPU).") : "";
    } catch (e) { errBox.replaceChildren(h("div", {class: "errbox"}, e.message)); }
  }
  const cards = (CFG.cards || []).filter((c) => c.ipv4);
  const cardOpts = (empty) => [["", empty], ...cards.map((c) => [c.ipv4, `${c.name} · ${c.ipv4}${c.label ? " · " + c.label : ""}`])];
  const isTx = () => ed.mode === "transcode" || ed.mode === "transcode_logo";
  function ensureCustom() {
    if (!ed.custom) { const p = CFG.profiles.find((x) => x.id === ed.profile_id); ed.custom = JSON.parse(JSON.stringify(p || newStream().custom)); ed.custom.name = "custom"; }
    ed.custom.mode = ed.mode === "transcode_logo" ? "transcode" : ed.mode;
  }
  let showOpts = false;
  // XAccel-style "Stream" block: id, name, category, bouquets, sources, flags, schedules, switches
  function streamSection() {
    const yesNo = (v, set) => select([["0", "No"], ["1", "Yes"]], v ? "1" : "0", (x) => { set(x === "1"); draw(); schedulePreview(); });
    const row = (label, help, ...input) => h("div", {class: "xrow"}, h("div", {class: "xlabel"}, h("span", {class: "xtag"}, label), help ? h("div", {class: "small mute"}, help) : null), h("div", {class: "xin"}, ...input));
    const io = ed.input_options || {};
    const setIO = (f) => { f(io); ed.input_options = io; schedulePreview(); };
    const cats = CFG.categories || [], bqs = CFG.bouquets || [];
    const flags = [["genpts", "+genpts"], ["igndts", "+igndts"], ["discardcorrupt", "+discardcorrupt"], ["nobuffer", "+nobuffer"]];
    return h("section", {class: "card sect"}, h("h2", {}, isNew ? "New stream" : `Stream ${ed.id} settings`),
      row("Stream ID", null, h("input", {value: isNew ? "(given on save)" : ed.id, readonly: true})),
      row("Stream Name", null, txt(ed.name, (x) => { ed.name = x; }, {placeholder: "ten1 hd"})),
      row("Category", cats.length ? null : "No categories yet: add them under CATEGORY in the menu.",
        select([["", "(none)"], ...cats.map((c) => [c.name, `${c.name} · ${c.type}`])], ed.category || "", (x) => { ed.category = x; })),
      row("Bouquets", bqs.length ? null : "No bouquets yet: add them under BOUQUET in the menu.",
        bqs.length ? chips(bqs.map((b) => [b.name, b.name]), (k) => (ed.bouquets || []).includes(k), (k) => {
          ed.bouquets = (ed.bouquets || []).includes(k) ? ed.bouquets.filter((x) => x !== k) : [...(ed.bouquets || []), k]; draw();
        }) : h("span", {class: "mute small"}, "-")),
      row("Source Stream", "URL #1 is the main input. If it fails 3 times quickly the next URL is used.",
        ...ed.sources.map((u, i) => h("div", {class: "urlrow"},
          h("span", {class: "urlno"}, `URL #${i + 1}`),
          txt(u, (x) => { ed.sources[i] = x; schedulePreview(); }, {placeholder: i === 0 ? "udp://239.10.1.5:5000 or http://.../index.m3u8" : "backup URL", class: "mono"}),
          h("button", {type: "button", class: "btn small", title: "Probe: list the channels and streams inside", onclick: () => scanDialog(i)}, "Probe"),
          h("button", {type: "button", class: "btn small" + (showOpts ? " on" : ""), title: "Input settings (user agent, headers, proxy, timeout)", onclick: () => { showOpts = !showOpts; draw(); }}, "⚙"),
          i > 0 ? h("button", {type: "button", class: "btn small danger", title: "Remove", onclick: () => { ed.sources.splice(i, 1); draw(); schedulePreview(); }}, "✕") : null)),
        h("div", {class: "row", style: "gap:10px;align-items:center"}, h("button", {type: "button", class: "chip", onclick: () => { ed.sources.push(""); draw(); }}, "+ Add URL"), h("span", {class: "small mute"}, "Detected:"), kindPill),
        showOpts ? h("div", {class: "optbox"},
          h("div", {class: "grid2"}, field("User-Agent", txt(io.user_agent, (x) => setIO((o) => o.user_agent = x), {placeholder: "e.g. VLC/3.0.20"})),
            field("HTTP proxy", txt(io.proxy, (x) => setIO((o) => o.proxy = x), {placeholder: "http://proxy:3128"}))),
          h("div", {class: "grid2"}, field("Extra headers (one per line)", h("textarea", {rows: 3, oninput: (e) => setIO((o) => o.headers = e.target.value), placeholder: "Referer: http://example.com/"}, io.headers || "")),
            field("Timeout (seconds)", num(io.timeout_sec || 0, (x) => setIO((o) => o.timeout_sec = x), {min: 0, max: 300}), "0 = 10 seconds")),
          h("div", {class: "small mute"}, "Used for HTTP, HTTPS and HLS sources.")) : null),
      row("Read from card", "For multicast: the network card the receiver sends to.", select(cardOpts("Any card"), ed.input_nic, (x) => { ed.input_nic = x; schedulePreview(); })),
      row("Program (MPTS)", "0 = whole input. Probe shows the list.", h("div", {class: "row", style: "gap:10px;align-items:center;flex-wrap:nowrap"},
        num(ed.program, (x) => { ed.program = x; schedulePreview(); }, {min: 0, style: "max-width:160px"}),
        h("a", {href: "#", onclick: (e) => { e.preventDefault(); location.hash = `#/split?url=${encodeURIComponent(ed.sources[0] || "")}&nic=${encodeURIComponent(ed.input_nic || "")}`; }}, "Many channels in one stream? Split them"))),
      row("Format Flags", null, h("div", {class: "checks"}, flags.map(([f, l]) => h("label", {}, h("input", {type: "checkbox", checked: (ed.format_flags || []).includes(f), onchange: (e) => {
        ed.format_flags = (ed.format_flags || []).filter((x) => x !== f); if (e.target.checked) ed.format_flags.push(f); schedulePreview(); }}), l)))),
      row("Sleep Schedule", "Times the channel is stopped, e.g. 02:00-06:00. Several: comma between.",
        txt((ed.sleep_schedule || []).join(", "), (x) => { ed.sleep_schedule = x.split(",").map((y) => y.trim()).filter(Boolean); schedulePreview(); }, {placeholder: "02:00-06:00"})),
      row("Timeshift", "Keeps the last N seconds as HLS so viewers can go back (0 = off).",
        h("div", {class: "unit"}, num(ed.timeshift || 0, (x) => { ed.timeshift = x; schedulePreview(); }, {min: 0, max: 21600, step: 60}), h("span", {}, "Seconds"))),
      row("Restart Schedule", "Restarts (or starts) the channel at these times.", schedPicker(ed, "restart_schedule")),
      row("Stop Schedule", "Stops the channel at these times.", schedPicker(ed, "stop_schedule")),
      row("Direct Source", "Yes = no FFmpeg; viewers are sent straight to URL #1.", yesNo(ed.direct_source, (v) => ed.direct_source = v)),
      row("Stream On Demand", "Yes = starts when the first viewer connects, stops after 60 s without viewers.", yesNo(ed.on_demand, (v) => ed.on_demand = v)),
      row("Rate Emulation", "Yes only for files (reads at real-time speed).", yesNo(ed.rate_emulation, (v) => ed.rate_emulation = v)),
      row("Enabled", "Starts with the server.", yesNo(ed.enabled, (v) => ed.enabled = v)));
  }
  // schedPicker: XAccel-style weekdays / hours / minutes (several each)
  function schedPicker(obj, key) {
    const sc = obj[key] || {weekdays: [], hours: [], minutes: []};
    const tog = (list, v) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v].sort((a, b) => a - b));
    const upd = (f) => { f(sc); obj[key] = sc.hours.length ? sc : null; draw(); };
    const days = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
    const mini = (vals, list, label, on) => h("div", {class: "minichips"}, vals.map((v) => h("button", {type: "button", class: "mc" + (list.includes(v) ? " on" : ""), onclick: () => on(v)}, label(v))));
    const summary = sc.hours.length ? `${sc.weekdays.length ? sc.weekdays.map((d) => days[d]).join(",") : "every day"} at ${sc.hours.flatMap((hh) => (sc.minutes.length ? sc.minutes : [0]).map((mm) => `${String(hh).padStart(2, "0")}:${String(mm).padStart(2, "0")}`)).join(", ")}` : "off";
    return h("details", {class: "sched"}, h("summary", {}, summary),
      h("div", {class: "small mute"}, "weekdays (none = every day)"), mini([0, 1, 2, 3, 4, 5, 6], sc.weekdays, (d) => days[d], (v) => upd((o) => o.weekdays = tog(o.weekdays, v))),
      h("div", {class: "small mute"}, "hours"), mini([...Array(24).keys()], sc.hours, (v) => String(v).padStart(2, "0"), (v) => upd((o) => o.hours = tog(o.hours, v))),
      h("div", {class: "small mute"}, "minutes (none = :00)"), mini([...Array(12).keys()].map((x) => x * 5), sc.minutes, (v) => ":" + String(v).padStart(2, "0"), (v) => upd((o) => o.minutes = tog(o.minutes, v))),
      sc.hours.length ? h("button", {type: "button", class: "btn small danger", onclick: () => { obj[key] = null; draw(); }}, "Clear") : null);
  }
  function draw() {
    const c = ed.custom; const usingProfile = !c;
    const sections = [];
    sections.push(streamSection());
    // modes
    const modeCard = (k, title, desc, note) => h("button", {type: "button", class: "mode" + (ed.mode === k ? " on" : ""), onclick: () => {
      ed.mode = k;
      if (k === "copy" || k === "audio") ensureCustom();
      if (k === "transcode_logo" && !ed.overlay) ed.overlay = {image: "", name: "", x: "W-w-24", y: "24", opacity: 0.9, size_pct: 12};
      if (k !== "transcode_logo") ed.overlay = null;
      if (ed.custom) ed.custom.mode = k === "transcode_logo" ? "transcode" : k;
      draw(); schedulePreview();
    }}, h("b", {}, title), h("span", {}, desc), h("em", {}, note));
    sections.push(h("section", {class: "card sect"}, h("h2", {}, "What should the panel do with it?"), h("div", {class: "modes"},
      modeCard("copy", "Copy to copy", "Video and audio go out exactly as they come in.", "No GPU, almost no CPU"),
      modeCard("audio", "Video copy, audio change", "Video stays untouched. Only the audio is re-encoded.", "No GPU, very low CPU"),
      modeCard("transcode", "Full GPU transcode", "Change resolution and bitrate, and make several variants.", "Uses the encoder of the chosen card"),
      modeCard("transcode_logo", "GPU transcode with logo", "Everything above, and a logo is placed on the video.", "Uses the encoder, logo added on the GPU"))));
    // audio track pick (fixes a channel whose first audio track is silent/broken)
    sections.push(h("section", {class: "card sect"}, h("h2", {}, "Audio track"),
      field("Which audio to send out",
        select([[0, "All tracks (default)"], [1, "Track 1"], [2, "Track 2"], [3, "Track 3"], [4, "Track 4"], [5, "Track 5"], [6, "Track 6"]], ed.audio_track || 0, (x) => { ed.audio_track = Number(x); schedulePreview(); }),
        "If a channel plays but has no sound, its first audio track may be silent — pick Track 2, 3 … until you hear it.")));
    // input timing (fixes HD feeds whose PTS run fast, so copy plays at 2x/3x)
    sections.push(h("section", {class: "card sect"}, h("h2", {}, "Speed / timing"),
      field("If the stream runs faster than 1x",
        select([[0, "Auto (fix by itself)"], [1, "Normal (no change)"], [0.5, "Halve ÷2 (for 2x feeds)"], [0.3333, "Third ÷3 (for 3x feeds)"]], ed.its_scale || 0, (x) => { ed.its_scale = Number(x); schedulePreview(); }),
        "Some HD H.264 channels stamp their timestamps 2x/3x fast, so a copy plays at 2x/3x. Auto detects it and re-times to 1x; or force ÷2 / ÷3 yourself.")));
    // video
    if (isTx()) {
      const profOpts = [["custom", "Custom settings for this channel"], ...CFG.profiles.filter((p) => p.mode === "transcode" || p.mode === "transcode_logo").map((p) => [String(p.id), "Profile: " + p.name])];
      const vsec = [h("h2", {}, "Video and GPU"), field("Settings from", select(profOpts, usingProfile ? String(ed.profile_id) : "custom", (x) => {
        if (x === "custom") ensureCustom(); else { ed.custom = null; ed.profile_id = Number(x); }
        draw(); schedulePreview();
      }))];
      if (usingProfile) {
        const p = CFG.profiles.find((x) => x.id === ed.profile_id) || {};
        vsec.push(h("div", {class: "okbox"}, `${p.name}: ` + (p.video || []).map((x) => `${x.height}p ${(x.bitrate_kbps / 1000).toFixed(1)} Mbps`).join(", ") + ` · ${(p.video || [])[0]?.codec.includes("hevc") ? "HEVC" : "H.264"} · audio ${(p.audio || [])[0]?.codec || "copy"} ${(p.audio || [])[0]?.bitrate_kbps || ""}k`),
          h("div", {class: "small mute"}, "Change the profile on the Profiles page; every channel using it follows."));
      } else {
        const hevc = (c.video[0]?.codec || "").includes("hevc") || (c.video[0]?.codec || "").includes("265");
        const has = (k) => c.video.some((x) => x.height === VARIANTS[k][1]);
        vsec.push(h("div", {class: "grid2"},
          field("Video codec", chips([["h264", "H.264"], ["hevc", "HEVC"]], (k) => (k === "hevc") === hevc, (k) => {
            c.video.forEach((x) => { x.codec = k === "hevc" ? "hevc_nvenc" : "h264_nvenc"; const vk = Object.keys(VARIANTS).find((n) => VARIANTS[n][1] === x.height); if (vk) x.bitrate_kbps = VARIANTS[vk][k === "hevc" ? 3 : 2]; });
            draw(); schedulePreview();
          })),
          field("Variants (one output each)", chips(Object.keys(VARIANTS).map((k) => [k, k]), has, (k) => {
            if (has(k)) { if (c.video.length > 1) c.video = c.video.filter((x) => x.height !== VARIANTS[k][1]); }
            else c.video.push({codec: hevc ? "hevc_nvenc" : "h264_nvenc", width: VARIANTS[k][0], height: VARIANTS[k][1], rc: "cbr", bitrate_kbps: VARIANTS[k][hevc ? 3 : 2]});
            c.video.sort((a, b) => b.height - a.height);
            ed.outputs.forEach((o) => { if (o.variant >= c.video.length) o.variant = c.video.length - 1; });
            draw(); schedulePreview();
          }))));
        vsec.push(h("div", {class: "grid4"}, c.video.map((x) => field(`${x.height}p bitrate (kbps)`, num(x.bitrate_kbps, (n) => { x.bitrate_kbps = n; schedulePreview(); }, {min: 100, step: 100})))));
      }
      vsec.push(h("div", {class: "grid2"},
        field("Which card encodes this channel?", chips([["auto", "Auto"], ...(CFG.gpus || []).map((g) => [String(g.index), gpuShort(g.name)]), ["cpu", "CPU"]], (k) => String(ed.gpu || "auto") === k, (k) => { ed.gpu = k; draw(); schedulePreview(); }), "Auto picks the card with fewer channels and lower encoder load."),
        usingProfile ? h("div") : field("Speed profile", select([["low_latency", "Low latency (recommended)"], ["balanced", "Balanced"], ["quality", "Best quality (more delay)"]], c.speed || "low_latency", (x) => { c.speed = x; schedulePreview(); }))));
      sections.push(h("section", {class: "card sect"}, vsec));
    }
    // audio
    if (ed.mode !== "copy" && c) {
      const a0 = c.audio[0] || (c.audio[0] = {codec: "aac", bitrate_kbps: 128});
      sections.push(h("section", {class: "card sect"}, h("h2", {}, "Audio"),
        (CFG.audio_presets || []).length ? field("Audio preset", select([["", "Choose a preset..."], ...CFG.audio_presets.map((p) => [p.id, `${p.name} (${p.codec} ${p.bitrate_kbps}k)`])], "", (x) => {
          const p = CFG.audio_presets.find((q) => String(q.id) === x); if (!p) return;
          c.audio = [{codec: p.codec, bitrate_kbps: p.bitrate_kbps}]; c.audio_channels = p.channels; draw(); schedulePreview();
        })) : null,
        h("div", {class: "grid3"},
          field("Audio codec", chips([["aac", "AAC"], ["ac3", "AC3"], ["libmp3lame", "MP3"], ["copy", "Copy"]], (k) => a0.codec === k, (k) => { a0.codec = k; draw(); schedulePreview(); })),
          field("Audio bitrate", select([[64, "64 kbps"], [96, "96 kbps"], [128, "128 kbps"], [160, "160 kbps"], [192, "192 kbps"], [256, "256 kbps"], [384, "384 kbps"]], a0.bitrate_kbps, (x) => { a0.bitrate_kbps = Number(x); schedulePreview(); })),
          field("Channels", select([[2, "Stereo"], [1, "Mono"], [6, "5.1"], [0, "Keep source"]], c.audio_channels || 0, (x) => { c.audio_channels = Number(x); schedulePreview(); }))),
        field("Audio track", select([["a:0", "Track 1 (default)"], ["a:1", "Track 2"], ["a:2", "Track 3"], ["a:3", "Track 4"], ["a", "All tracks"]], ed.audio_map || "a:0", (x) => { ed.audio_map = x; schedulePreview(); }))));
    }
    // logo
    if (ed.mode === "transcode_logo") {
      const o = ed.overlay;
      const pos = {tr: ["W-w-24", "24"], tl: ["24", "24"], br: ["W-w-24", "H-h-24"], bl: ["24", "H-h-24"]};
      const curPos = Object.keys(pos).find((k) => pos[k][0] === o.x && pos[k][1] === o.y);
      sections.push(h("section", {class: "card sect"}, h("h2", {}, "Logo"),
        h("div", {class: "logos"}, (CFG.logos || []).map((l) => h("div", {},
          h("div", {class: "logo" + (o.image === l.path ? " on" : ""), onclick: () => { o.image = l.path; o.name = l.name; draw(); schedulePreview(); }}, h("img", {src: `/api/logos/${encodeURIComponent(l.name)}/image`, alt: l.name})),
          h("div", {class: "logocap"}, h("span", {}, l.name), h("span", {class: "mute small"}, `used by ${l.used_by}`)))),
          h("div", {}, h("div", {class: "logo", onclick: () => location.hash = "#/profiles"}, "Upload a logo on the Profiles page"), h("div", {class: "logocap mute"}, "PNG, transparent background"))),
        h("div", {class: "grid2"},
          field("Position", chips([["tr", "Top right"], ["tl", "Top left"], ["br", "Bottom right"], ["bl", "Bottom left"]], (k) => k === curPos, (k) => { [o.x, o.y] = pos[k]; draw(); schedulePreview(); })),
          h("div", {class: "sect", style: "gap:10px"},
            field(`Size: ${o.size_pct || 0}% of video width`, h("input", {type: "range", min: 3, max: 30, value: o.size_pct || 12, onchange: (e) => { o.size_pct = Number(e.target.value); draw(); schedulePreview(); }})),
            field(`Opacity: ${Math.round((o.opacity || 1) * 100)}%`, h("input", {type: "range", min: 10, max: 100, value: Math.round((o.opacity || 1) * 100), onchange: (e) => { o.opacity = Number(e.target.value) / 100; draw(); schedulePreview(); }}))))));
    }
    // text on video
    if (isTx()) {
      const t = ed.overlay_text || {text: "", pos: "tr", font_size: 32, color: "white", box: false, x: 100, y: 100};
      const setT = (f) => { f(t); ed.overlay_text = t; schedulePreview(); };
      const noDT = CFG.ffmpeg && CFG.ffmpeg.found && !CFG.ffmpeg.drawtext;
      sections.push(h("section", {class: "card sect"}, h("h2", {}, "Text on video"),
        noDT ? h("div", {class: "errbox"}, "This server's FFmpeg has no drawtext filter, so the text is skipped until FFmpeg is rebuilt with libharfbuzz (the channel still runs).") : null,
        h("div", {class: "grid2"},
          field("Text (empty = no text)", txt(t.text, (x) => setT((o) => o.text = x), {placeholder: "e.g. Star Plus HD · www.example.com", maxlength: 500}),
            !isNew ? "Changing only these words updates the running channel live, without a restart." : null),
          field("Position", chips([["tl", "Top left"], ["tc", "Top centre"], ["tr", "Top right"], ["bl", "Bottom left"], ["bc", "Bottom centre"], ["br", "Bottom right"]], (k) => (t.pos || "") === k, (k) => { setT((o) => o.pos = k); draw(); }))),
        h("div", {class: "grid3"},
          field(`Size: ${t.font_size || 32} px`, h("input", {type: "range", min: 14, max: 96, value: t.font_size || 32, onchange: (e) => { setT((o) => o.font_size = Number(e.target.value)); draw(); }})),
          field("Colour", chips([["white", "White"], ["yellow", "Yellow"], ["#4ade80", "Green"], ["black", "Black"]], (k) => (t.color || "white") === k, (k) => { setT((o) => o.color = k); draw(); })),
          h("label", {style: "flex-direction:row;align-items:center;gap:8px;margin-top:24px"}, h("input", {type: "checkbox", checked: t.box, onchange: (e) => setT((o) => o.box = e.target.checked)}), "Dark box behind the text"))));
    }
    // outputs
    const nvar = isTx() ? ((c ? c.video : (CFG.profiles.find((p) => p.id === ed.profile_id) || {}).video) || []).length : 1;
    const varLabels = isTx() ? ((c ? c.video : (CFG.profiles.find((p) => p.id === ed.profile_id) || {}).video) || []).map((x) => x.height + "p") : ["Source"];
    sections.push(h("section", {class: "card sect"}, h("h2", {}, "Where does it go?"),
      ed.outputs.length ? ed.outputs.map((o, i) => h("div", {class: "outrow"},
        field("Format", select(OUT_TYPES, o.type, (x) => { o.type = x; if (!NEEDS_URL[x]) delete o.url; draw(); schedulePreview(); })),
        NEEDS_URL[o.type] ? field("Address", txt(o.url, (x) => { o.url = x; schedulePreview(); }, {placeholder: NEEDS_URL[o.type], class: "mono"})) : h("label", {}, "Address", h("div", {class: "small mono", style: "padding:12px 0;color:var(--soft);word-break:break-all"}, outHint(o.type, ed.id, o.nic))),
        o.type === "jpeg" || o.type === "icecast" ? h("div") : field("Variant", select([...(["hls", "hls_fmp4", "dash", "mss", "http_ts"].includes(o.type) && nvar > 1 ? [[-1, "All (ABR)"]] : []), ...varLabels.map((l, k) => [k, l])], o.variant ?? 0, (x) => { o.variant = Number(x); schedulePreview(); })),
        o.type === "udp" ? field("Send out through card", select(cardOpts("Default route"), o.nic, (x) => { o.nic = x; schedulePreview(); }))
          : SERVED.includes(o.type) ? field("Viewers come in through card", select(cardOpts("All cards"), o.nic, (x) => { o.nic = x; draw(); }), o.nic ? "Only this card's IP answers (and 127.0.0.1 on this server)." : null)
          : h("div"),
        h("button", {type: "button", class: "btn small danger", title: "Remove", onclick: () => { ed.outputs.splice(i, 1); draw(); schedulePreview(); }}, "✕"))) : h("div", {class: "mute"}, "No outputs yet."),
      h("div", {class: "chips"}, [["udp", "+ UDP / multicast"], ["hls", "+ HLS"], ["http_ts", "+ HTTP-TS"], ["srt", "+ SRT"], ["dash", "+ DASH"], ["rtmp", "+ RTMP"], ["jpeg", "+ JPEG preview"], ["more", "+ Other..."]].map(([t, l]) =>
        h("button", {type: "button", class: "chip", onclick: () => { ed.outputs.push({type: t === "more" ? "rtsp" : t, variant: ["hls", "dash", "http_ts"].includes(t) && nvar > 1 ? -1 : 0, ...(t === "jpeg" ? {seconds: 10} : {})}); draw(); schedulePreview(); }}, l)))));
    // advanced
    sections.push(advanced(ed, c, schedulePreview, draw, true));
    // buttons
    sections.push(h("div", {class: "actions"},
      isNew ? null : h("button", {class: "btn danger", onclick: async () => { if (!confirm(`Delete ${ed.name}?`)) return; try { await post(`/api/streams/${ed.id}`, {}, "DELETE"); toast("Deleted"); location.hash = "#/streams"; } catch (e) { toast(e.message, true); } }}, "Delete"),
      h("a", {class: "btn", href: "#/streams"}, "Cancel"),
      h("button", {class: "btn", onclick: () => save(false)}, "Save"),
      h("button", {class: "btn primary", onclick: () => save(true)}, "Save and start")));
    left.replaceChildren(...sections);
  }
  async function save(start) {
    ed.sources = ed.sources.map((s) => (s || "").trim()).filter(Boolean);
    try {
      const r = await post(isNew ? `/api/streams?start=${start ? 1 : 0}` : `/api/streams/${ed.id}?start=${start ? 1 : 0}`, ed, isNew ? "POST" : "PUT");
      if (start && !isNew) await post(`/api/streams/${r.id}/start`, {}).catch(() => {});
      toast(start ? "Saved and started" : "Saved"); location.hash = "#/streams";
    } catch (e) { if (!ed.sources.length) ed.sources = [""]; toast(e.message, true); }
  }
  async function scanDialog(i = 0) {
    const url = ed.sources[i];
    if (!url) return toast("Enter the URL first", true);
    const msg = h("div", {class: "mute"});
    const body = h("div", {class: "sect"}, h("div", {class: "mono small"}, url), msg);
    dialog(`Probe URL #${i + 1}`, body);
    const stop = countdown(msg, 10);
    try {
      const r = await post("/api/scan", {url, nic: ed.input_nic, seconds: 5});
      stop();
      body.replaceChildren(h("div", {class: "okbox"}, scanSummary(r)), h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Status", "Program", "Name", "Video", "Audio", "Bitrate", "Lost", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, r.programs.map((p) => h("tr", {}, h("td", {}, livePill(p)), h("td", {class: "mono"}, p.program), h("td", {}, p.name), h("td", {}, p.video), h("td", {}, p.audio), h("td", {}, p.kbps ? kbps(p.kbps) : "-"),
          h("td", {}, h("span", {class: "pill " + (p.lost ? "warn" : "live")}, p.lost ? p.lost + " lost" : "0")),
          h("td", {}, h("button", {class: "btn small", onclick: () => { ed.program = p.program; if (!ed.name) ed.name = p.name; $("dlg").close(); draw(); schedulePreview(); }}, "Use this"))))))),
        r.programs.length > 1 ? h("a", {href: `#/split?url=${encodeURIComponent(ed.sources[0])}&nic=${encodeURIComponent(ed.input_nic || "")}`, onclick: () => $("dlg").close()}, `Split all ${r.programs.length} channels`) : null);
    } catch (e) { stop(); body.replaceChildren(h("div", {class: "errbox"}, e.message)); }
  }
  draw(); preview();
}
function outHint(type, id, nic) {
  const b = streamBase(id || "<id>", nic);
  return {http_ts: `${b}/index.ts`, hls: `${b}/index.m3u8`, hls_fmp4: `${b}/fmp4/index.m3u8`, dash: `${b}/dash/manifest.mpd`,
    mss: `${b}/mss/Manifest`, jpeg: `${b}/preview.jpg`, file: "1-hour files in /var/lib/tcpanel/rec"}[type] || "";
}
const SERVED = ["http_ts", "hls", "hls_fmp4", "dash", "mss", "jpeg"];

function advanced(ed, c, changed, redraw, forStream = false) {
  const P = c || null; // profile-level fields only for custom settings
  const ch = (f) => (x) => { f(x); changed(); };
  const flags = ["genpts", "igndts", "discardcorrupt", "nobuffer"];
  ed.limits = ed.limits || {};
  return h("details", {class: "card adv"}, h("summary", {}, "Advanced settings (XAccel style)"),
    h("div", {class: "sect", style: "margin-top:16px"},
      P ? [h("h3", {}, "Video"),
        h("div", {class: "grid4"},
          field("Frame rate", num(P.frame_rate, ch((x) => P.frame_rate = x)), "0 = keep"),
          field("Keyframe every (frames)", num(P.keyframe_frames, ch((x) => P.keyframe_frames = x))),
          field("Video profile", select([["", "Auto"], ["baseline", "Baseline"], ["main", "Main"], ["high", "High"]], P.video_profile || "", ch((x) => P.video_profile = x))),
          field("Video level", txt(P.video_level, ch((x) => P.video_level = x), {placeholder: "auto, 4.0, 4.1"})),
          field("Pixel format", select([["", "Auto"], ["yuv420p", "yuv420p"], ["nv12", "nv12"]], P.pixel_format || "", ch((x) => P.pixel_format = x))),
          field("Aspect ratio", select([["", "Auto"], ["16:9", "16:9"], ["4:3", "4:3"]], P.aspect_ratio || "", ch((x) => P.aspect_ratio = x))),
          field("Video sync", select([["", "Auto"], ["cfr", "CFR"], ["vfr", "VFR"], ["passthrough", "Passthrough"]], P.video_sync || "", ch((x) => P.video_sync = x)))),
        h("div", {class: "checks"}, h("label", {}, h("input", {type: "checkbox", checked: P.deinterlace, onchange: (e) => { P.deinterlace = e.target.checked; changed(); }}), "Deinterlace (FTA 1080i/576i)"),
          h("label", {}, h("input", {type: "checkbox", checked: P.subtitle_copy, onchange: (e) => { P.subtitle_copy = e.target.checked; if (P.subtitle_copy && !ed.subtitle_map) ed.subtitle_map = "s:0?"; changed(); }}), "Copy subtitles")),
        forStream ? null : h("h3", {}, "Overlay text"),
        forStream ? null : h("div", {class: "grid4"},
          field("Text", txt(P.overlay_text?.text, ch((x) => { P.overlay_text = Object.assign({x: 100, y: 100, font_size: 28, color: "white"}, P.overlay_text || {}, {text: x}); if (!x) P.overlay_text = null; }))),
          field("x", num(P.overlay_text?.x, ch((x) => { if (P.overlay_text) P.overlay_text.x = x; }))), field("y", num(P.overlay_text?.y, ch((x) => { if (P.overlay_text) P.overlay_text.y = x; }))),
          field("Font size", num(P.overlay_text?.font_size, ch((x) => { if (P.overlay_text) P.overlay_text.font_size = x; })))),
        h("h3", {}, "Delogo (blur an old logo)"),
        h("div", {class: "grid4"}, ["x", "y", "w", "h"].map((k) => field(k, num(P.delogo?.[k.toUpperCase()], ch((x) => { P.delogo = Object.assign({X: 0, Y: 0, W: 0, H: 0}, P.delogo || {}); P.delogo[k.toUpperCase()] = x; }))))),
        h("h3", {}, "Audio"),
        h("div", {class: "grid4"},
          field("Sample rate", select([[0, "Keep"], [44100, "44100 Hz"], [48000, "48000 Hz"]], P.audio_sample_rate || 0, ch((x) => P.audio_sample_rate = Number(x)))),
          field("Volume", num(P.audio_volume || 1, ch((x) => P.audio_volume = x), {step: 0.1, min: 0, max: 5})))]
        : h("div", {class: "small mute"}, "Video and audio details come from the chosen profile."),
      h("h3", {}, "Input"),
      h("div", {class: "grid2"}, field("Decoder", select([["auto", "Auto: GPU, switch to CPU if this input fails (recommended)"], ["gpu", "GPU only (NVDEC)"], ["cpu", "CPU decode, GPU encode"]], ed.decoder || "auto", ch((x) => ed.decoder = x)),
        "Some IPTV/FTA inputs break GPU decoding (\"Impossible to convert between the formats\"). CPU decode then uploads each frame once; scaling and encoding stay on the GPU.")),

      h("div", {class: "grid4"}, field("Video map", txt(ed.video_map, ch((x) => ed.video_map = x), {placeholder: "v:0"})), field("Subtitle map", txt(ed.subtitle_map, ch((x) => ed.subtitle_map = x), {placeholder: "s:0?"}))),
      h("h3", {}, "MPEG-TS service"),
      h("div", {class: "grid4"},
        field("Service ID", num(ed.service_id, ch((x) => ed.service_id = x))), field("Service name", txt(ed.service_name, ch((x) => ed.service_name = x))),
        field("Provider", txt(ed.service_provider, ch((x) => ed.service_provider = x))),
        field("Service type", select([["", "Default"], ["digital_tv", "Digital TV"], ["digital_radio", "Radio"], ["advanced_codec_digital_hdtv", "HD (H.264)"], ["hevc_digital_hdtv", "HD (HEVC)"]], ed.service_type || "", ch((x) => ed.service_type = x))),
        field("PMT start PID", num(ed.pmt_start_pid, ch((x) => ed.pmt_start_pid = x))), field("Start PID", num(ed.start_pid, ch((x) => ed.start_pid = x)))),
      h("h3", {}, "Colour"),
      h("div", {class: "grid4"}, [["color_range", ["", "tv", "pc"]], ["color_space", ["", "bt709", "bt470bg", "smpte170m"]], ["color_primaries", ["", "bt709", "bt470bg", "smpte170m"]], ["color_trc", ["", "bt709", "smpte170m"]]].map(([k, opts]) =>
        field(k.replace("_", " "), select(opts.map((o) => [o, o || "Auto"]), ed[k] || "", ch((x) => ed[k] = x))))),
      h("h3", {}, "Watchdog"),
      h("div", {class: "grid4"},
        field("Restart if speed below", num(ed.limits.min_speed, ch((x) => ed.limits.min_speed = x), {step: 0.05}), "0.9 = 90% of real time, for 30 s"),
        field("Restart if fps below", num(ed.limits.min_fps, ch((x) => ed.limits.min_fps = x))),
        field("Restart after errors / minute", num(ed.limits.error_max, ch((x) => ed.limits.error_max = x)), "0 = off"),
        field("EPG channel ID", txt(ed.epg_channel_id, (x) => { ed.epg_channel_id = x; })))));
}

// ------------------------------------------------------------------ profiles, logos, audio
async function pageProfiles() {
  await loadCfg();
  const v = $("view");
  const usedBy = (id) => CFG.streams.filter((s) => !s.custom && s.profile_id === id).length;
  const logoName = h("input", {placeholder: "name, e.g. ten1", style: "max-width:200px"}), logoFile = h("input", {type: "file", accept: "image/png"});
  const ap = {name: "", codec: "aac", bitrate_kbps: 128, channels: 2};
  v.replaceChildren(
    h("div", {class: "head"}, h("div", {}, h("h1", {}, "Profiles, logos and audio"), h("div", {class: "mute small"}, "Make a setup once, then pick it on any channel.")),
      h("a", {class: "btn primary", href: "#/profile/new"}, "Add profile")),
    h("section", {class: "card"}, h("h2", {}, "Video profiles (variants)"),
      CFG.profiles.length ? h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Profile", "Mode", "Variants", "Codec", "Audio", "Used by", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, CFG.profiles.map((p) => h("tr", {}, h("td", {style: "font-weight:500;color:#fff"}, p.name), h("td", {}, h("span", {class: "pill " + (MODES[p.mode] || ["", ""])[1]}, (MODES[p.mode] || [p.mode])[0])),
          h("td", {}, (p.video || []).map((x) => `${x.height ? x.height + "p" : "source"} ${(x.bitrate_kbps / 1000).toFixed(1)} Mbps`).join(", ") || "-"),
          h("td", {}, (p.video || [])[0] ? ((p.video[0].codec || "").includes("hevc") || (p.video[0].codec || "").includes("265") ? "HEVC" : "H.264") : "-"),
          h("td", {}, (p.audio || [])[0] ? `${p.audio[0].codec.replace("libmp3lame", "mp3").toUpperCase()} ${p.audio[0].bitrate_kbps}k ${({1: "mono", 2: "stereo", 6: "5.1"})[p.audio_channels] || ""}` : "copy"),
          h("td", {}, plural(usedBy(p.id), "channel")),
          h("td", {}, h("div", {class: "row", style: "gap:6px;flex-wrap:nowrap"}, h("a", {class: "btn small", href: "#/profile/" + p.id}, "Edit"),
            h("button", {class: "btn small danger", onclick: async () => { if (!confirm("Delete profile " + p.name + "?")) return; try { await post("/api/profiles/" + p.id, {}, "DELETE"); route(); } catch (e) { toast(e.message, true); } }}, "Delete")))))))) : h("div", {class: "mute"}, "No profiles yet.")),
    h("section", {class: "card"}, h("h2", {}, "Logo library"),
      h("div", {class: "logos"}, (CFG.logos || []).map((l) => h("div", {}, h("div", {class: "logo"}, h("img", {src: `/api/logos/${encodeURIComponent(l.name)}/image`, alt: l.name})),
        h("div", {class: "logocap"}, h("b", {style: "color:#fff;font-weight:500"}, l.name), h("span", {class: "mute small"}, `used by ${plural(l.used_by, "channel")} `,
          h("a", {href: "#", onclick: async (e) => { e.preventDefault(); if (!confirm("Delete logo " + l.name + "?")) return; try { await post("/api/logos/" + encodeURIComponent(l.name), {}, "DELETE"); route(); } catch (er) { toast(er.message, true); } }}, "delete"))))),
        h("div", {}, h("div", {class: "logoup"}, logoName, logoFile,
          h("button", {class: "btn small", onclick: async () => {
            if (!logoFile.files[0]) return toast("Choose a PNG file", true);
            const fd = new FormData(); fd.append("name", logoName.value.trim()); fd.append("file", logoFile.files[0]);
            try { await post("/api/logos", fd); toast("Logo uploaded"); route(); } catch (e) { toast(e.message, true); }
          }}, "Upload")), h("div", {class: "logocap"}, h("b", {style: "color:#fff;font-weight:500"}, "Upload a PNG"), h("span", {class: "mute small"}, "Transparent background works best"))))),
    h("section", {class: "card"}, h("h2", {}, "Audio presets"),
      h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Preset", "Codec", "Bitrate", "Channels", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, (CFG.audio_presets || []).map((p) => h("tr", {}, h("td", {style: "color:#fff;font-weight:500"}, p.name), h("td", {}, p.codec.replace("libmp3lame", "mp3").toUpperCase()), h("td", {}, p.bitrate_kbps + " kbps"),
          h("td", {}, ({0: "Keep source", 1: "Mono", 2: "Stereo", 6: "5.1"})[p.channels] || p.channels),
          h("td", {}, h("button", {class: "btn small danger", onclick: async () => { try { await post("/api/audio-presets/" + p.id, {}, "DELETE"); route(); } catch (e) { toast(e.message, true); } }}, "Delete")))),
          h("tr", {}, h("td", {}, txt("", (x) => ap.name = x, {placeholder: "New preset name"})),
            h("td", {}, select([["aac", "AAC"], ["ac3", "AC3"], ["libmp3lame", "MP3"]], ap.codec, (x) => ap.codec = x)),
            h("td", {}, select([[64, "64"], [96, "96"], [128, "128"], [192, "192"], [256, "256"], [384, "384"]], ap.bitrate_kbps, (x) => ap.bitrate_kbps = Number(x))),
            h("td", {}, select([[2, "Stereo"], [1, "Mono"], [6, "5.1"], [0, "Keep source"]], ap.channels, (x) => ap.channels = Number(x))),
            h("td", {}, h("button", {class: "btn small", onclick: async () => { try { await post("/api/audio-presets", ap); route(); } catch (e) { toast(e.message, true); } }}, "Add"))))))));
}

async function pageProfileEditor(idStr) {
  await loadCfg();
  const isNew = !idStr || idStr === "new";
  const o = isNew ? {id: 0, name: "", mode: "transcode", speed: "low_latency", video: [{codec: "h264_nvenc", width: 1920, height: 1080, rc: "cbr", bitrate_kbps: 6000}, {codec: "h264_nvenc", width: 1280, height: 720, rc: "cbr", bitrate_kbps: 3000}],
    keyframe_frames: 50, deinterlace: true, audio: [{codec: "aac", bitrate_kbps: 128}], audio_channels: 2, audio_sample_rate: 48000, audio_volume: 1} : CFG.profiles.find((p) => String(p.id) === idStr);
  if (!o) throw new Error("Profile not found");
  const p = JSON.parse(JSON.stringify(o));
  const v = $("view"); const body = h("div", {class: "col", style: "display:flex;flex-direction:column;gap:24px;max-width:1000px"});
  function draw() {
    const hevc = (p.video[0]?.codec || "").includes("hevc");
    const has = (k) => p.video.some((x) => x.height === VARIANTS[k][1]);
    const a0 = p.audio[0] || (p.audio[0] = {codec: "aac", bitrate_kbps: 128});
    body.replaceChildren(
      h("section", {class: "card sect"}, h("h2", {}, "Profile"),
        h("div", {class: "grid2"}, field("Name", txt(p.name, (x) => p.name = x, {placeholder: "Sports ladder"})),
          field("Speed profile", select([["low_latency", "Low latency (recommended)"], ["balanced", "Balanced"], ["quality", "Best quality"]], p.speed || "low_latency", (x) => p.speed = x))),
        h("div", {class: "grid2"},
          field("Video codec", chips([["h264", "H.264"], ["hevc", "HEVC"]], (k) => (k === "hevc") === hevc, (k) => { p.video.forEach((x) => { x.codec = k === "hevc" ? "hevc_nvenc" : "h264_nvenc"; }); draw(); })),
          field("Variants", chips(Object.keys(VARIANTS).map((k) => [k, k]), has, (k) => {
            if (has(k)) { if (p.video.length > 1) p.video = p.video.filter((x) => x.height !== VARIANTS[k][1]); }
            else p.video.push({codec: hevc ? "hevc_nvenc" : "h264_nvenc", width: VARIANTS[k][0], height: VARIANTS[k][1], rc: "cbr", bitrate_kbps: VARIANTS[k][hevc ? 3 : 2]});
            p.video.sort((a, b) => b.height - a.height); draw();
          }))),
        h("div", {class: "grid4"}, p.video.map((x) => field(`${x.height}p bitrate (kbps)`, num(x.bitrate_kbps, (n) => x.bitrate_kbps = n, {min: 100, step: 100})))),
        h("h3", {}, "Audio"),
        h("div", {class: "grid3"},
          field("Codec", chips([["aac", "AAC"], ["ac3", "AC3"], ["libmp3lame", "MP3"], ["copy", "Copy"]], (k) => a0.codec === k, (k) => { a0.codec = k; draw(); })),
          field("Bitrate", select([[64, "64 kbps"], [96, "96 kbps"], [128, "128 kbps"], [192, "192 kbps"], [256, "256 kbps"], [384, "384 kbps"]], a0.bitrate_kbps, (x) => a0.bitrate_kbps = Number(x))),
          field("Channels", select([[2, "Stereo"], [1, "Mono"], [6, "5.1"], [0, "Keep source"]], p.audio_channels || 0, (x) => p.audio_channels = Number(x))))),
      profileAdvanced(p),
      h("div", {class: "actions"}, h("a", {class: "btn", href: "#/profiles"}, "Cancel"),
        h("button", {class: "btn primary", onclick: async () => { try { await post(isNew ? "/api/profiles" : "/api/profiles/" + p.id, p, isNew ? "POST" : "PUT"); toast("Profile saved"); location.hash = "#/profiles"; } catch (e) { toast(e.message, true); } }}, "Save profile")));
  }
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, isNew ? "New profile" : p.name), h("div", {class: "mute small"}, "Every channel that uses this profile follows these settings.")), h("a", {href: "#/profiles"}, "Back to profiles")), body);
  draw();
}
function profileAdvanced(p) {
  const d = advanced({format_flags: [], limits: {}}, p, () => {}, () => {});
  // keep only the profile-level part (video, overlay text, delogo, audio)
  const sect = d.querySelector(".sect"); const kids = [...sect.children]; const cut = kids.findIndex((k) => k.tagName === "H3" && k.textContent === "Input");
  kids.slice(cut).forEach((k) => k.remove());
  d.querySelector("summary").textContent = "Advanced video and audio settings";
  return d;
}

// ------------------------------------------------------------------ split
async function pageSplit(params) {
  await loadCfg();
  const st = {url: params.get("url") || "", nic: params.get("nic") || "", mode: "copy", prefix: "", first: "udp://239.20.1.1:5000", step: "port", outNic: "", profile: (CFG.profiles.find((p) => p.mode !== "copy") || {}).id || 0, gpu: "auto", start: true};
  let res = null, sel = new Set(), scanning = false, stopCount = null;
  st.out = "http_ts";                 // default output for every channel (UDP optional)
  const rowOut = {}, rowName = {};     // per-channel output and name
  const det = new Set();               // channels whose PMT detail is open
  const outOf = (p) => rowOut[p.program] || st.out;
  const nameOf = (p) => (rowName[p.program] ?? (p.name || `Program ${p.program}`));
  const usesUDP = () => !res || res.programs.some((p) => sel.has(p.program) && outOf(p) === "udp");
  // channels already in the panel: same input + program, or same name
  const existing = (p) => {
    const key = sourceKey(st.url);
    let s = CFG.streams.find((x) => (x.sources || []).some((u) => sourceKey(u) === key) && x.program === p.program);
    if (s) return {s, why: "same input and program"};
    const nm = (st.prefix + nameOf(p)).trim().toLowerCase();
    s = CFG.streams.find((x) => (x.name || "").trim().toLowerCase() === nm);
    return s ? {s, why: "same name"} : null;
  };
  // inputs already used by channels, grouped by address
  const inputs = (() => {
    const m = new Map();
    for (const s of CFG.streams) for (const u of (s.sources || []).slice(0, 1)) {
      if (!u || /^dvb:\/\//i.test(u)) continue; const k = sourceKey(u);
      if (!m.has(k)) m.set(k, {url: u, nic: s.input_nic || "", chans: []});
      m.get(k).chans.push(s);
    }
    return [...m.values()].sort((a, b) => b.chans.length - a.chans.length);
  })();
  const saved = h("section", {class: "card"});
  const scanMsg = h("span", {class: "mute"});
  const cards = (CFG.cards || []).filter((c) => c.ipv4);
  const cardOpts = (empty) => [["", empty], ...cards.map((c) => [c.ipv4, `${c.name} · ${c.ipv4}${c.label ? " · " + c.label : ""}`])];
  const v = $("view"); const top = h("section", {class: "card sect"}), list = h("section", {class: "card"}), foot = h("div", {class: "actions"});
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Split one stream into channels"), h("div", {class: "mute small"}, "Scan a multicast with many channels (MPTS), pick the ones you want, and the panel makes one channel each."))),
    h("div", {class: "editor"}, h("div", {class: "col"}, saved, top, list, foot),
      h("div", {class: "sticky"}, h("section", {class: "card"}, h("h2", {}, "How the split works"), h("ol", {style: "margin:0;padding-left:20px;display:flex;flex-direction:column;gap:10px;color:var(--soft)"},
        h("li", {}, "The panel reads the input for a few seconds and lists every channel (program) inside it."),
        h("li", {}, "Each new channel takes only its own program, with its own video, audio and subtitles."),
        h("li", {}, "In copy mode nothing is re-encoded, so picture and sound stay exactly as they arrived."),
        h("li", {}, "Every channel is a normal channel afterwards. You can start, stop, edit or move each one on its own."))),
        h("section", {class: "card"}, h("h2", {}, "Keeping the data clean"), h("p", {class: "soft", style: "margin:0"}, "The panel enlarges the network buffers and counts lost packets (MPEG-TS continuity errors) for every channel during the scan. A channel with lost packets shows an amber number, so you can fix the cable or receiver before viewers notice.")))));
  function outAddr(i) {
    try {
      const u = st.first.replace(/^udp:\/\//, ""); const [ip, port] = [u.slice(0, u.lastIndexOf(":")), Number(u.slice(u.lastIndexOf(":") + 1))];
      if (st.step === "ip") { const p = ip.split(".").map(Number); let n = ((p[0] << 24) >>> 0) + (p[1] << 16) + (p[2] << 8) + p[3] + i; return `udp://${[n >>> 24, (n >> 16) & 255, (n >> 8) & 255, n & 255].join(".")}:${port}`; }
      return `udp://${ip}:${port + i}`;
    } catch { return "?"; }
  }
  function drawSaved() {
    if (!inputs.length) { saved.style.display = "none"; return; }
    const cur = sourceKey(st.url);
    saved.replaceChildren(h("h2", {}, `Inputs already in the panel (${inputs.length})`),
      h("div", {class: "small mute", style: "margin:-6px 0 12px"}, "Rescan an input to add the channels that are still missing. Channels already added are marked and skipped."),
      h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Input", "Read from card", "Channels", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, inputs.map((g) => h("tr", {class: sourceKey(g.url) === cur ? "sel" : ""},
          h("td", {class: "mono small", style: "word-break:break-all"}, g.url),
          h("td", {class: "small"}, g.nic || ((g.url.match(/:\/\/([a-z][\w.-]*)@/i) || [])[1]) || "-"),
          h("td", {}, h("details", {}, h("summary", {class: "small"}, `${g.chans.length} channel${g.chans.length > 1 ? "s" : ""}`),
            h("div", {style: "display:flex;flex-direction:column;gap:4px;margin-top:6px"}, g.chans.map((c) => h("a", {class: "small", href: `#/stream/${c.id}`}, `#${c.id} · ${c.name}${c.program ? " (program " + c.program + ")" : ""}`))))),
          h("td", {}, h("div", {class: "row", style: "gap:6px;justify-content:flex-end"},
            h("button", {class: "btn small primary", disabled: scanning, onclick: () => { st.url = g.url; st.nic = g.nic; drawSaved(); drawTop(); doScan(); }}, "Rescan"),
            h("a", {class: "btn small", href: `#/stream/${g.chans[0].id}`}, "Edit")))))))));
  }
  function drawTop() {
    top.replaceChildren(h("h2", {}, "Input"),
      h("div", {class: "grid2"}, field("Multicast / input address", txt(st.url, (x) => st.url = x, {placeholder: "udp://239.10.1.5:5000", class: "mono"})),
        field("Read from card", select(cardOpts("Any card"), st.nic, (x) => st.nic = x))),
      h("div", {class: "actions", style: "justify-content:flex-start"}, h("button", {class: "btn primary", disabled: scanning, onclick: doScan}, scanning ? "Scanning..." : "Scan input"), scanMsg,
        h("span", {class: "small mute"}, "Astra style works too: udp://card@239.1.1.1:1234")),
      h("h2", {style: "margin-top:12px"}, "How should the new channels be made?"),
      h("div", {class: "grid2"},
        field("Processing", chips([["copy", "Copy to copy"], ["audio", "Video copy, audio AAC"], ["transcode", "GPU transcode"]], (k) => st.mode === k, (k) => { st.mode = k; drawTop(); }),
          st.mode === "copy" ? "Recommended. No re-encoding, so no quality loss and almost no CPU." : ""),
        field("Name prefix (optional)", txt(st.prefix, (x) => st.prefix = x, {placeholder: "Example: Cable-"}))),
      st.mode === "transcode" ? h("div", {class: "grid2"}, field("Video profile", select(CFG.profiles.filter((p) => p.mode !== "copy" && p.mode !== "audio").map((p) => [p.id, p.name]), st.profile, (x) => st.profile = Number(x))),
        field("GPU", select([["auto", "Auto"], ...(CFG.gpus || []).map((g) => [String(g.index), gpuShort(g.name)])], st.gpu, (x) => st.gpu = x))) : null,
      field("Output for the new channels (you can change each channel in the list below)",
        chips(OUTS.map(([k, l]) => [k, l.replace(/ \(.*\)/, "")]), (k) => st.out === k, (k) => { st.out = k; for (const key of Object.keys(rowOut)) delete rowOut[key]; drawTop(); drawList(); }),
        st.out === "udp" ? "UDP to another server or a multicast network." : "Viewers or other panels pull the channel from this server over HTTP."),
      !usesUDP() ? null : h("div", {class: "grid2"}, field("First output address (UDP unicast or multicast)", txt(st.first, (x) => { st.first = x; drawList(); }, {class: "mono"})),
        field("Address for the next channels", chips([["port", "Port +1 each"], ["ip", "IP +1 each"]], (k) => st.step === k, (k) => { st.step = k; drawTop(); drawList(); }),
          st.step === "port" ? "Same IP for all, the port goes up by one for every channel." : "Same port for all, the last number of the IP goes up by one.")),
      h("div", {class: "grid2"}, field(usesUDP() ? "Output card (UDP goes out through it; HTTP viewers come in through it)" : "Viewers come in through card", select(cardOpts(usesUDP() ? "Default route / all cards" : "All cards"), st.outNic, (x) => { st.outNic = x; drawList(); }),
          st.outNic ? `HTTP links use ${st.outNic}; only that card answers.` : null),
        h("label", {}, "Protection", h("a", {href: "#/network", style: "padding-top:12px"}, "Network cards and protection"))));
  }
  function drawList() {
    if (!res) { list.replaceChildren(h("h2", {}, "Channels found"), h("div", {class: "mute"}, "Scan an input to see its channels.")); foot.replaceChildren(); return; }
    const udpOrder = res.programs.filter((p) => sel.has(p.program) && outOf(p) === "udp").map((p) => p.program);
    const allOn = res.programs.length > 0 && res.programs.every((p) => sel.has(p.program));
    const addr = (p) => {
      const o = outOf(p), base = streamBase("<new id>", st.outNic);
      if (o === "udp") return outAddr(udpOrder.indexOf(p.program));
      if (o === "http_ts") return base + "/index.ts";
      if (o === "hls") return base + "/index.m3u8";
      return base + "/index.ts + .m3u8";
    };
    const exc = new Map(res.programs.map((p) => [p.program, existing(p)]));
    const ex = (p) => exc.get(p.program);
    const tick = (checked, on, title) => h("input", {type: "checkbox", checked, title, onchange: (e) => on(e.target.checked)});
    list.replaceChildren(h("div", {class: "head", style: "margin-bottom:16px"}, h("div", {}, h("h2", {}, `Channels found (${res.programs.length})`), h("div", {class: "small", style: "color:#86efac;margin-top:4px"}, scanSummary(res))),
      h("div", {class: "row", style: "gap:8px"}, h("button", {class: "btn", onclick: () => { res.programs.filter((p) => p.live && !p.scrambled && !ex(p)).forEach((p) => sel.add(p.program)); drawTop(); drawList(); }}, "Select live (new only)"),
        h("button", {class: "btn", onclick: () => { sel.clear(); drawTop(); drawList(); }}, "Select none"))),
      h("div", {class: "tablewrap"}, h("table", {class: "t", style: "min-width:1150px"}, h("thead", {}, h("tr", {},
        h("th", {}, tick(allOn, (v) => { res.programs.forEach((p) => (v ? sel.add(p.program) : sel.delete(p.program))); drawTop(); drawList(); }, "Select all")),
        ...["Status", "Channel name", "Program", "Video", "Audio", "Bitrate", "Lost", "Output", "Address"].map((x) => h("th", {}, x)))),
        h("tbody", {}, res.programs.flatMap((p) => { const on = sel.has(p.program); const open = det.has(p.program);
          const rows = [h("tr", {class: on ? "" : "dim"},
            h("td", {}, tick(on, (v) => { v ? sel.add(p.program) : sel.delete(p.program); drawTop(); drawList(); })),
            h("td", {}, livePill(p), ex(p) ? h("div", {style: "margin-top:6px"}, h("a", {class: "pill warn", href: `#/stream/${ex(p).s.id}`, title: ex(p).why}, `Already added · #${ex(p).s.id}`)) : null),
            h("td", {style: "min-width:200px"}, txt(nameOf(p), (x) => { rowName[p.program] = x; }, {placeholder: `Program ${p.program}`}),
              p.provider ? h("div", {class: "sub"}, p.provider) : null,
              detailLines(p).length ? h("a", {class: "small", style: "cursor:pointer;color:var(--accent)", onclick: () => { open ? det.delete(p.program) : det.add(p.program); drawList(); }}, open ? "hide details" : "details") : null),
            h("td", {class: "mono small"}, p.program), h("td", {}, p.video), h("td", {}, p.audio),
            h("td", {}, p.kbps ? kbps(p.kbps) : "-"), h("td", {}, h("span", {class: "pill " + (p.lost ? "warn" : "live")}, p.lost ? p.lost + " lost" : "0")),
            h("td", {style: "min-width:190px"}, select(OUTS, outOf(p), (x) => { rowOut[p.program] = x; drawTop(); drawList(); }, {disabled: !on})),
            h("td", {class: "mono small"}, on ? addr(p) : h("span", {class: "mute"}, "Not imported")))];
          if (open) rows.push(h("tr", {class: "detrow"}, h("td"), h("td", {colspan: 8}, h("div", {class: "det"}, detailLines(p).map((l) => h("div", {}, l))))));
          return rows;
        })))),
      h("p", {class: "small mute"}, `Measured for ${res.seconds_measured} seconds. Names come from the stream's SDT; type your own where it is empty.` +
        (exc.size && [...exc.values()].some(Boolean) ? " Channels marked \"Already added\" are left out; tick one only if you really want a second copy." : "")));
    foot.replaceChildren(h("span", {class: "mute"}, `${sel.size} of ${res.programs.length} channels selected`),
      h("label", {style: "flex-direction:row;align-items:center;gap:8px"}, h("input", {type: "checkbox", checked: st.start, onchange: (e) => st.start = e.target.checked}), "Start them now"),
      h("a", {class: "btn", href: "#/streams"}, "Cancel"),
      h("button", {class: "btn primary", disabled: !sel.size, onclick: create}, `Create ${sel.size} channels`));
  }
  async function doScan() {
    if (!st.url) return toast("Enter the input address", true);
    scanning = true; drawSaved(); drawTop(); stopCount = countdown(scanMsg, 10);
    try { res = await post("/api/scan", {url: st.url, nic: st.nic, seconds: 5}); sel = new Set(res.programs.filter((p) => p.live && !p.scrambled && !existing(p)).map((p) => p.program)); scanMsg.textContent = ""; }
    catch (e) { scanMsg.textContent = ""; list.replaceChildren(h("h2", {}, "Channels found"), h("div", {class: "errbox"}, e.message)); toast("Scan failed", true); }
    stopCount(); scanning = false; drawSaved(); drawTop(); if (res) drawList();
  }
  async function create() {
    const progs = res.programs.filter((p) => sel.has(p.program)).map((p) => ({program: p.program, name: nameOf(p).trim(), output: outOf(p), force: !!existing(p),
      video_pid: (p.pmt && p.pmt.video && p.pmt.video[0] && p.pmt.video[0].pid) || 0,
      audio_pids: (p.pmt && p.pmt.audio || []).map((e) => e.pid)}));
    try {
      const r = await post("/api/split", {url: st.url, input_nic: st.nic, mode: st.mode, prefix: st.prefix, first_output: st.first, step: st.step, output_nic: st.outNic, profile_id: st.profile, gpu: st.gpu, programs: progs, start: st.start});
      const sk = (r.skipped || []).length;
      toast(`${r.created.length} channels created` + (sk ? `, ${sk} already there (skipped)` : "")); location.hash = "#/streams";
    } catch (e) { toast(e.message, true); }
  }
  drawSaved(); drawTop(); drawList();
  if (st.url && params.get("scan") === "1") doScan();
}

// ------------------------------------------------------------------ network
async function pageNetwork() {
  let N = await api("/api/network");
  const S = N.settings; S.cards = S.cards || {};
  const v = $("view"); const tbody = h("tbody"), rules = h("pre", {class: "cmd"}), sw = h("div");
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Network cards and protection"), h("div", {class: "mute small"}, "Each stream is tied to one card. Streams and IGMP stay off your main network.")),
      h("button", {class: "btn primary", onclick: save}, "Save")),
    h("section", {class: "card"}, h("h2", {}, "Cards on this server"), h("div", {class: "tablewrap"}, h("table", {class: "t", style: "min-width:900px"},
      h("thead", {}, h("tr", {}, ["Card", "Address", "Used for", "Label", "Link", "Traffic in", "Traffic out", "Protection"].map((x) => h("th", {}, x)))), tbody))),
    h("section", {class: "card"}, h("h2", {}, "Keep streams and IGMP out of your main network"), sw),
    h("section", {class: "card"}, h("h2", {}, "Firewall rules"), h("p", {class: "small mute", style: "margin-top:0"}, "Kept in tcpanel's own iptables chains (TCPANEL_IN / OUT / FWD). Rules of XUI, Astra or anything else are not touched. Applied by the tcpanel-netguard service a few seconds after Save."), rules));
  function draw() {
    tbody.replaceChildren(...N.cards.map((c) => {
      const cs = S.cards[c.name] || (S.cards[c.name] = {role: "", label: ""});
      const prot = cs.role === "main" ? (S.block_multicast_main ? ["Multicast blocked", "live"] : ["Not blocked", "warn"]) : cs.role === "input" ? ["Input only", "blue"] : cs.role === "output" ? ["Output only", "purple"] : ["-", ""];
      return h("tr", {}, h("td", {style: "color:#fff;font-weight:500"}, c.name), h("td", {class: "mono small"}, (c.addresses || []).filter((a) => !a.includes(":")).join(", ") || "-"),
        h("td", {}, select([["", "Not used"], ["main", "Main network and panel"], ["input", "FTA input (multicast in)"], ["output", "Output (direct cable)"]], cs.role, (x) => { cs.role = x; draw(); }, {style: "min-width:200px"})),
        h("td", {}, txt(cs.label, (x) => cs.label = x, {placeholder: "e.g. cable to server A", style: "min-width:180px"})),
        h("td", {}, c.speed_mbps ? (c.speed_mbps >= 1000 ? c.speed_mbps / 1000 + " Gbps" : c.speed_mbps + " Mbps") : (c.up ? "up" : "down")),
        h("td", {}, mbps(c.rx_mbps)), h("td", {}, mbps(c.tx_mbps)), h("td", {}, h("span", {class: "pill " + prot[1]}, prot[0])));
    }));
    const row = (k, title, desc) => h("div", {class: "switchrow"}, h("div", {}, h("b", {}, title), h("p", {}, desc)), toggle(S[k], (x) => { S[k] = x; draw(); }));
    sw.replaceChildren(
      row("block_multicast_main", "Block multicast and IGMP on the main network card", "Nothing from the streams or from IGMP can leave or enter through the main card, so your office or customer network stays clean. Do not turn on if XUI or Astra read multicast on that card."),
      row("no_forward_multicast", "Never pass multicast from one card to another", "The server only reads on the input card and writes on the output card you pick. It does not act as a router for multicast."),
      row("ttl1", "TTL 1 on every output", "Output packets die at the first router, so they cannot travel further than the cable they are sent on. Always set by the panel on UDP outputs."),
      row("tie_to_card", "Tie each stream to its card", "Every multicast input and output must name its card, so a stream can never use the wrong one."));
    rules.textContent = (N.rules || []).map((r) => "iptables " + r.join(" ")).join("\n") || "(no rules)";
  }
  async function save() {
    try { const r = await post("/api/network", S); N.rules = r.rules; draw(); toast("Saved. Firewall rules are applied in a few seconds."); } catch (e) { toast(e.message, true); }
  }
  draw();
  timer = setInterval(async () => { try { const n = await api("/api/network"); N.cards = n.cards; draw(); } catch {} }, 4000);
}

// ------------------------------------------------------------------ logs
async function pageLogs(params) {
  await loadCfg();
  const v = $("view"); const ev = h("div", {class: "events"}), logBox = h("pre", {class: "cmd", style: "max-height:600px"}, "Choose a stream.");
  let sid = params.get("stream") || "";
  v.replaceChildren(h("div", {class: "head"}, h("h1", {}, "Logs and events")),
    h("div", {class: "row"},
      h("section", {class: "card", style: "flex:1 1 380px"}, h("h2", {}, "Recent events"), ev),
      h("section", {class: "card", style: "flex:2 1 520px"}, h("div", {class: "head", style: "margin-bottom:12px"}, h("h2", {}, "FFmpeg log"),
        select([["", "Choose a stream"], ...CFG.streams.map((s) => [s.id, `${s.id} · ${s.name}`])], sid, (x) => { sid = x; refresh(); }, {style: "max-width:320px"})),
        logBox, h("div", {class: "actions", style: "margin-top:12px"}, h("button", {class: "btn small", onclick: async () => { if (!sid) return; const r = await api(`/api/streams/${sid}/command`).catch((e) => ({preview: e.message})); dialog("FFmpeg command", h("pre", {}, r.preview)); }}, "Show command")))));
  async function refresh() {
    const e = await api("/api/events").catch(() => []);
    ev.replaceChildren(...(e.length ? e.slice(0, 80).map((x) => h("div", {class: x.bad ? "bad" : ""}, h("time", {}, tm(x.time)), h("span", {}, x.text))) : [h("div", {class: "mute"}, "Nothing yet.")]));
    if (sid) { const l = await api(`/api/streams/${sid}/log`).catch(() => null); logBox.textContent = (l || []).join("\n") || "(empty: stream not started yet)"; logBox.scrollTop = logBox.scrollHeight; }
  }
  await refresh(); timer = setInterval(refresh, 4000);
}

// ------------------------------------------------------------------ settings
async function pageSettings() {
  const s = await api("/api/settings");
  const f = {username: s.username, email: s.email || "", panel_listen: s.panel_listen, stream_listen: s.stream_listen || "", current_password: "", new_password: "", confirm_password: ""};
  const msg = h("p", {class: "small"}), tok = h("input", {value: s.api_token, readonly: true, class: "mono"});
  const v = $("view");
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Settings"), h("div", {class: "mute small"}, "Login, ports and API token of this panel."))),
    h("section", {class: "card sect", style: "max-width:760px"},
      h("h2", {}, "Account"),
      h("div", {class: "grid2"}, field("Username", txt(f.username, (x) => f.username = x)), field("Email", txt(f.email, (x) => f.email = x, {type: "email"}))),
      h("div", {class: "grid2"}, field("New password", txt("", (x) => f.new_password = x, {type: "password", autocomplete: "new-password"}), "Leave empty to keep"),
        field("Confirm new password", txt("", (x) => f.confirm_password = x, {type: "password", autocomplete: "new-password"}))),
      h("h2", {style: "margin-top:8px"}, "Server ports"),
      h("div", {class: "grid2"}, field("Panel address (IP:port)", txt(f.panel_listen, (x) => f.panel_listen = x, {class: "mono"}), "Panel and API. The panel moves there after Save."),
        field("Stream address (IP:port)", txt(f.stream_listen, (x) => f.stream_listen = x, {class: "mono", placeholder: "empty = same as panel"}), "HLS, HTTP-TS, DASH ... for viewers.")),
      h("h2", {style: "margin-top:8px"}, "API token"),
      h("div", {class: "row", style: "gap:8px;flex-wrap:nowrap"}, tok, h("button", {class: "btn", onclick: async () => { if (!confirm("Make a new API token? Programs using the old one stop working.")) return; try { tok.value = (await post("/api/settings/token", {})).api_token; } catch (e) { toast(e.message, true); } }}, "New token")),
      h("h2", {style: "margin-top:8px"}, "Confirm"),
      field("Current password (needed to save)", txt("", (x) => f.current_password = x, {type: "password", autocomplete: "current-password"})),
      h("div", {class: "actions"}, msg, h("button", {class: "btn primary", onclick: async () => {
        msg.className = "small"; msg.textContent = "Saving...";
        try {
          const r = await post("/api/settings", f);
          if (r.moved) { const url = `${location.protocol}//${location.hostname}:${r.panel_listen.split(":").pop()}/`; msg.textContent = `Saved. Moving to ${url}`; setTimeout(() => location.href = url, 2500); }
          else if (r.relogin) { msg.textContent = "Saved. Please log in again."; setTimeout(showLogin, 1500); }
          else msg.textContent = "Saved.";
        } catch (e) { msg.className = "small err"; msg.textContent = e.message; }
      }}, "Save"))));
}

// ------------------------------------------------------------------ categories, bouquets, planned
async function pageCategories() {
  await loadCfg();
  const v = $("view"); const nw = {name: "", type: "live"};
  const count = (n) => CFG.streams.filter((s) => s.category === n).length;
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Categories"), h("div", {class: "mute small"}, "Group channels (Sports, News, Movies ...). Pick the category in each stream's settings."))),
    h("section", {class: "card"}, h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Name", "Type", "Channels", ""].map((x) => h("th", {}, x)))),
      h("tbody", {}, (CFG.categories || []).map((c) => { const e = {...c};
        return h("tr", {}, h("td", {}, txt(e.name, (x) => e.name = x)), h("td", {}, select([["live", "Live"], ["movie", "Movie"], ["series", "Series"], ["radio", "Radio"]], e.type, (x) => e.type = x)),
          h("td", {}, count(c.name)),
          h("td", {}, h("div", {class: "row", style: "gap:6px;flex-wrap:nowrap"},
            h("button", {class: "btn small", onclick: async () => { try { await post("/api/categories", e); toast("Saved"); route(); } catch (er) { toast(er.message, true); } }}, "Save"),
            h("button", {class: "btn small danger", onclick: async () => { if (!confirm(`Delete category ${c.name}? Its channels keep running, without a category.`)) return; try { await post("/api/categories/" + c.id, {}, "DELETE"); route(); } catch (er) { toast(er.message, true); } }}, "Delete"))));
      }),
        h("tr", {}, h("td", {}, txt("", (x) => nw.name = x, {placeholder: "New category, e.g. Sports"})), h("td", {}, select([["live", "Live"], ["movie", "Movie"], ["series", "Series"], ["radio", "Radio"]], "live", (x) => nw.type = x)), h("td", {}, ""),
          h("td", {}, h("button", {class: "btn small primary", onclick: async () => { try { await post("/api/categories", nw); toast("Category added"); route(); } catch (er) { toast(er.message, true); } }}, "Add"))))))));
}

async function pageBouquets() {
  await loadCfg();
  const v = $("view"); let editing = null; const nw = {name: ""};
  const members = (n) => CFG.streams.filter((s) => (s.bouquets || []).includes(n));
  function draw() {
    v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Bouquets"), h("div", {class: "mute small"}, "Named lists of channels. Later, packages for subscribers are made from bouquets."))),
      h("section", {class: "card"}, h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Bouquet", "Channels", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, (CFG.bouquets || []).map((b) => h("tr", {}, h("td", {style: "color:#fff;font-weight:500"}, b.name), h("td", {}, members(b.name).map((s) => s.name).join(", ") || h("span", {class: "mute"}, "none")),
          h("td", {}, h("div", {class: "row", style: "gap:6px;flex-wrap:nowrap"},
            h("button", {class: "btn small", onclick: () => { editing = {id: b.id, name: b.name, streams: members(b.name).map((s) => s.id)}; draw(); }}, "Edit"),
            h("button", {class: "btn small danger", onclick: async () => { if (!confirm(`Delete bouquet ${b.name}?`)) return; try { await post("/api/bouquets/" + b.id, {}, "DELETE"); await loadCfg(); draw(); } catch (er) { toast(er.message, true); } }}, "Delete"))))),
          h("tr", {}, h("td", {}, txt("", (x) => nw.name = x, {placeholder: "New bouquet, e.g. Pakistan"})), h("td", {}, ""),
            h("td", {}, h("button", {class: "btn small primary", onclick: () => { editing = {id: 0, name: nw.name, streams: []}; draw(); }}, "Add"))))))),
      editing ? h("section", {class: "card sect"}, h("h2", {}, editing.id ? `Edit ${editing.name}` : "New bouquet"),
        field("Name", txt(editing.name, (x) => editing.name = x)),
        h("div", {class: "small mute"}, "Channels in this bouquet"),
        h("div", {class: "checks"}, CFG.streams.map((s) => h("label", {}, h("input", {type: "checkbox", checked: editing.streams.includes(s.id), onchange: (e) => {
          editing.streams = e.target.checked ? [...editing.streams, s.id] : editing.streams.filter((x) => x !== s.id); }}), s.name))),
        h("div", {class: "actions"}, h("button", {class: "btn", onclick: () => { editing = null; draw(); }}, "Cancel"),
          h("button", {class: "btn primary", onclick: async () => { try { await post("/api/bouquets", editing); toast("Bouquet saved"); editing = null; await loadCfg(); draw(); } catch (er) { toast(er.message, true); } }}, "Save bouquet"))) : null);
  }
  draw();
}

async function pagePlanned(key) {
  const [title, text] = PLANNED[key] || ["Coming later", ""];
  $("view").replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, title), h("div", {class: "mute small"}, "Part of the full IPTV panel (phase 2)."))),
    h("section", {class: "card sect"}, h("span", {class: "pill warn", style: "align-self:flex-start"}, "Not built yet"), h("p", {style: "margin:0;color:var(--soft)"}, text),
      h("p", {class: "small mute", style: "margin:0"}, "Phase 1 is the GPU transcoder. This section is in the menu so the layout is final; it gets its real page when it is built.")));
}

// ------------------------------------------------------------------ updates + diagnostics
async function pageUpdates() {
  const v = $("view"); const upBox = h("div", {class: "sect"}), diagPre = h("pre", {class: "cmd", style: "max-height:520px"}, "Press Create report."), diagMsg = h("div");
  let report = "";
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "Updates and diagnostics"), h("div", {class: "mute small"}, "New versions come from your private GitHub repo. Reports help find errors fast."))),
    h("section", {class: "card"}, h("h2", {}, "Updates"), upBox),
    h("section", {class: "card sect"}, h("h2", {}, "Diagnostics report"),
      h("p", {class: "small mute", style: "margin:0"}, "Collects versions, GPUs and driver, FFmpeg features, network cards, every channel with its last error, command and last log lines, and recent events. Passwords and tokens in addresses are replaced with ***."),
      h("div", {class: "actions", style: "justify-content:flex-start"},
        h("button", {class: "btn", onclick: async () => { diagPre.textContent = "Collecting..."; try { const r = await fetch("/api/diagnostics"); report = await r.text(); diagPre.textContent = report; } catch (e) { diagPre.textContent = e.message; } }}, "Create report"),
        h("a", {class: "btn", href: "/api/diagnostics?download=1"}, "Download .txt"),
        h("button", {class: "btn", onclick: async () => { try { await navigator.clipboard.writeText(report || await (await fetch("/api/diagnostics")).text()); toast("Report copied"); } catch { toast("Copy failed: use Download", true); } }}, "Copy"),
        h("button", {class: "btn primary", onclick: async () => {
          if (!confirm("Send the report to your private GitHub repo as an issue?")) return;
          try { await post("/api/diagnostics/send", {}); diagMsg.replaceChildren(h("div", {class: "okbox"}, "Sending... the result shows in the Updates box above in a few seconds.")); setTimeout(loadUp, 4000); } catch (e) { toast(e.message, true); }
        }}, "Send to GitHub")),
      diagMsg, diagPre));
  async function act(a) {
    if (a === "install" && !confirm("Install the new version now? The panel restarts and running channels restart for a few seconds.")) return;
    try { await post("/api/remote", {action: a}); toast(a === "install" ? "Installing..." : "Checking..."); } catch (e) { toast(e.message, true); }
    setTimeout(loadUp, a === "install" ? 8000 : 3000);
  }
  async function loadUp() {
    let r; try { r = await api("/api/remote"); } catch { return; }
    const s = r.status;
    upBox.replaceChildren(
      h("div", {class: "grid3"}, stat("Running version", r.running || "?", ""), stat("Newest on GitHub", s.latest || "-", s.time && s.time !== "0001-01-01T00:00:00Z" ? "checked " + new Date(s.time).toLocaleString() : "not checked yet"),
        stat("Repo", s.repo || "not set", s.configured ? "updates set up" : "run remote-setup on the server")),
      !s.configured ? h("div", {class: "errbox"}, "Updates are not set up yet. On the server run: sudo tcpanel-agent remote-setup  (it asks for the GitHub repo and a read-only token)") : null,
      s.message ? h("div", {class: s.state === "error" ? "errbox" : "okbox"}, s.message, s.diag_url && s.state === "diag_sent" ? h("span", {}, " ", h("a", {href: s.diag_url, target: "_blank", rel: "noopener"}, "Open issue")) : null) : null,
      s.notes && s.update_available ? h("div", {}, h("div", {class: "small mute"}, "What is new in " + s.latest), h("pre", {class: "cmd", style: "max-height:220px"}, s.notes)) : null,
      (s.current && r.running && s.current !== r.running) ? h("div", {class: "errbox"}, `Version ${s.current} is installed on disk, but the running panel is ${r.running}. Click Restart to run the installed version.`) : null,
      h("div", {class: "actions", style: "justify-content:flex-start"},
        h("button", {class: "btn", onclick: () => act("check")}, "Check for update"),
        h("button", {class: "btn primary", disabled: !(s.update_available), onclick: () => act("install")}, s.update_available ? `Install ${s.latest}` : "Install update"),
        h("button", {class: "btn", onclick: () => { if (confirm("Restart the panel now? Channels blip for a few seconds.")) act("restart"); }}, "Restart panel")));
  }
  await loadUp(); timer = setInterval(loadUp, 5000);
}

(async () => { try { const r = await api("/api/me"); csrf = r.csrf; showApp(r.user); } catch { showLogin(); } })();

// ------------------------------------------------------------------ DVB tuners
function sigBar(label, pct) {
  pct = Math.max(0, Math.min(100, pct || 0));
  const col = pct >= 60 ? "#4ade80" : pct >= 35 ? "#facc15" : "#f87171";
  return h("div", {class: "sigrow"}, h("span", {class: "mute small"}, label),
    h("div", {class: "sigbar"}, h("div", {style: `width:${pct}%;background:linear-gradient(90deg,#f87171,#facc15 40%,${col})`})), h("span", {class: "small mono"}, pct + "%"));
}
function tpLine(a) { return `${a.freq_mhz} ${a.pol} ${a.symbol_rate} · ${a.system === "dvbs" ? "DVB-S" : "DVB-S2"}${a.diseqc ? " · DiSEqC " + a.diseqc : ""}`; }

async function pageDVB(sub) {
  await loadCfg();
  if (sub) return dvbEditor(sub);
  const v = $("view");
  const grid = h("div", {class: "dvbgrid"}), devs = h("section", {class: "card"});
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, "DVB tuners"), h("div", {class: "mute small"}, "Tune a free tuner, scan it and add its channels. The signal of every card is watched in a separate process (Astra's cards too), so a tuner can never freeze the panel.")),
    h("a", {class: "btn primary", href: "#/dvb/new"}, "+ Add adapter")), grid, devs);
  async function refresh() {
    let d; try { d = await api("/api/dvb"); } catch (e) { grid.replaceChildren(h("div", {class: "errbox"}, e.message)); return; }
    const ads = d.adapters || [];
    grid.replaceChildren(...(ads.length ? ads.map((a) => {
      const st = a.stats || {};
      const state = !a.enabled ? ["Disabled", "mute"] : a.open ? (st.lock ? ["Locked", "live"] : ["No lock", "bad"]) : a.error ? ["Error", "bad"] : ["Idle", "mute"];
      return h("section", {class: "card dvbcard"},
        h("div", {class: "row", style: "justify-content:space-between;align-items:flex-start"},
          h("div", {}, h("div", {style: "font-weight:600;color:#fff"}, a.name), h("div", {class: "small mute mono"}, `adapter ${a.adapter} · ${tpLine(a)}`)),
          h("span", {class: "pill " + state[1]}, state[0])),
        a.stats_ok ? h("div", {style: "margin:10px 0 4px"}, sigBar("S", st.signal), sigBar("Q", st.quality),
          h("div", {class: "small mono mute"}, `ber:${st.ber} unc:${st.unc}${a.open ? " · " + kbps(a.kbps) : ""}`)) : null,
        a.error ? h("div", {class: "small", style: "color:#fca5a5;margin-top:6px"}, a.error) : null,
        !a.open && a.enabled && !a.error ? h("div", {class: "small mute", style: "margin-top:6px"}, "The tuner is tuned when one of its channels starts.") : null,
        h("div", {class: "chanchips"}, (a.channels || []).map((c) => h("a", {href: `#/stream/${c.id}`, class: "chanchip"}, c.name))),
        h("div", {class: "row", style: "gap:8px;margin-top:10px"},
          h("a", {class: "btn small primary", href: `#/dvb/${a.id}/scan`}, "Scan channels"),
          h("a", {class: "btn small", href: `#/dvb/${a.id}`}, "Edit")));
    }) : [h("section", {class: "card"}, h("div", {class: "mute"}, "No adapters yet. Pick a free tuner below and add one."))]));
    const used = new Map(ads.map((a) => [a.adapter, a]));
    const stPill = {free: ["Free", "live"], busy: ["Used by Astra", "warn"], panel: ["Panel", "live"], unknown: ["?", "mute"]};
    devs.replaceChildren(h("h2", {}, `Tuner cards in this server (${(d.devices || []).length})`),
      d.probe_stalled ? h("div", {class: "errbox", style: "margin:6px 0"}, "A tuner driver stopped answering, so signal watching is paused until the panel restarts. The panel and channels keep running. This usually means a TBS tuner is stuck — a reboot clears it.")
        : d.probe_ran === false ? h("div", {class: "mute small", style: "margin:-6px 0 12px"}, "Reading the tuners...") : h("div", {class: "small mute", style: "margin:-6px 0 12px"}, "\"Used by Astra\" = another program holds that tuner; pick a Free one. Signal is read without disturbing Astra."),
      h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Tuner", "Card", "State", "Signal", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, (d.devices || []).map((x) => {
          const a = used.get(x.adapter);
          const sp = a ? ["Panel: " + a.name, "live"] : (stPill[x.state] || stPill.unknown);
          return h("tr", {}, h("td", {class: "mono"}, x.adapter), h("td", {class: "small"}, `${x.name}${x.card ? " · PCI " + x.card : ""}`),
            h("td", {}, h("span", {class: "pill " + sp[1]}, sp[0])),
            h("td", {class: "small mono"}, x.stats_ok ? `S ${x.stats.signal}% · Q ${x.stats.quality}% · ber ${x.stats.ber} unc ${x.stats.unc}${x.stats.lock ? " · LOCK" : ""}` : "-"),
            h("td", {}, !a && x.state !== "busy" ? h("a", {class: "btn small", href: `#/dvb/new?adapter=${x.adapter}`}, "Add") : null));
        })))));
  }
  await refresh(); timer = setInterval(refresh, 3000);
}

// delAdapter deletes a tuner; if channels use it, it asks to delete them too.
async function delAdapter(a) {
  if (!confirm(`Delete tuner "${a.name}"?`)) return;
  try {
    await post(`/api/dvb/adapters/${a.id}`, {}, "DELETE");
    toast("Deleted"); location.hash = "#/dvb";
  } catch (e) {
    let info = null; try { info = JSON.parse(e.message); } catch {}
    if (info && info.needs_force) {
      const names = (info.channels || []).map((c) => c.name).join(", ");
      if (!confirm(`${info.channels.length} channel(s) use this tuner (${names}).

Delete the tuner AND these channels?`)) return;
      try { const r = await post(`/api/dvb/adapters/${a.id}?force=1`, {}, "DELETE"); toast(`Deleted tuner and ${r.removed_channels} channels`); location.hash = "#/dvb"; }
      catch (e2) { toast(e2.message, true); }
    } else { toast(e.message, true); }
  }
}

async function dvbEditor(sub) {
  const isNew = sub.startsWith("new");
  const q = new URLSearchParams(location.hash.split("?")[1] || "");
  let d = {devices: [], adapters: []}; try { d = await api("/api/dvb"); } catch {}

  const orig = isNew ? null : (d.adapters || []).find((a) => String(a.id) === sub);
  if (!isNew && !orig) { $("view").replaceChildren(h("div", {class: "errbox"}, "Adapter not found")); return; }
  const a = orig ? JSON.parse(JSON.stringify(orig)) : {name: "", enabled: true, adapter: Number(q.get("adapter") ?? 0),
    system: "dvbs2", freq_mhz: 11760, pol: "V", symbol_rate: 34270, modulation: "auto", lnb: "universal", lof1: 9750, lof2: 10600, slof: 11700, diseqc: 0, stream_id: 0};
  ["open", "kbps", "stats", "stats_ok", "error", "channels"].forEach((k) => delete a[k]);
  const v = $("view"); const left = h("div", {class: "col"}), result = h("div", {class: "mute small"}, "Test tunes the card for a few seconds and shows the lock and signal.");
  v.replaceChildren(h("div", {class: "head"}, h("div", {}, h("h1", {}, isNew ? "Add DVB adapter" : "Edit " + a.name), h("div", {class: "mute small"}, "One adapter = one tuner locked to one transponder. Its channels are added with Scan."))),
    h("div", {class: "editor"}, left, h("div", {class: "sticky"}, h("section", {class: "card"}, h("h2", {}, "Test the lock"), result,
      h("div", {class: "actions", style: "justify-content:flex-start"}, h("button", {class: "btn", onclick: test}, "Test lock"))))));
  const devOpts0 = () => {
    const ds = d.devices || [];
    const lbl = (x) => `${x.adapter} · ${x.name}${x.card ? " · PCI " + x.card : ""}`;
    const free = ds.filter((x) => x.state === "free" || x.state === "unknown").map((x) => [x.adapter, lbl(x)]);
    const taken = ds.filter((x) => x.state === "busy" || x.state === "panel").map((x) => [x.adapter, lbl(x) + (x.state === "panel" ? " · in the panel" : " · used by Astra")]);
    const groups = [];
    if (free.length) groups.push(["group", "Available", free]);
    if (taken.length) groups.push(["group", "Taken (do not pick)", taken]);
    return groups.length ? groups : ds.map((x) => [x.adapter, lbl(x)]);
  };
  function draw() {
    left.replaceChildren(
      h("section", {class: "card sect"}, h("h2", {}, "General"),
        h("div", {class: "grid2"}, field("Name", txt(a.name, (x) => a.name = x, {placeholder: "e.g. 12-12000-H-32720"})),
          field("Tuner", select(devOpts0().length ? devOpts0() : [[a.adapter, String(a.adapter)]], a.adapter, (x) => a.adapter = Number(x)), "Pick a tuner Astra does not use.")),
        h("label", {style: "flex-direction:row;align-items:center;gap:8px"}, h("input", {type: "checkbox", checked: a.enabled, onchange: (e) => a.enabled = e.target.checked}), "Enabled")),
      h("section", {class: "card sect"}, h("h2", {}, "Transponder"),
        h("div", {class: "grid2"}, field("Type", chips([["dvbs2", "DVB-S2"], ["dvbs", "DVB-S"]], (k) => a.system === k, (k) => { a.system = k; draw(); })),
          field("Polarisation", chips([["H", "Horizontal"], ["V", "Vertical"], ["L", "Left"], ["R", "Right"]], (k) => a.pol === k, (k) => { a.pol = k; draw(); }))),
        h("div", {class: "grid3"}, field("Frequency (MHz)", num(a.freq_mhz, (x) => a.freq_mhz = x, {placeholder: "11760"})),
          field("Symbol rate (kS/s)", num(a.symbol_rate, (x) => a.symbol_rate = x, {placeholder: "34270"})),
          field("Modulation", select([["auto", "Auto"], ["qpsk", "QPSK"], ["8psk", "8PSK"], ["16apsk", "16APSK"], ["32apsk", "32APSK"]], a.modulation, (x) => a.modulation = x)))),
      h("section", {class: "card sect"}, h("h2", {}, "LNB"),
        field("LNB type", chips([["universal", "Universal Ku (9750/10600)"], ["c", "C-band (5150)"], ["single", "Single LOF"]], (k) => a.lnb === k, (k) => { a.lnb = k; if (k === "c") a.lof1 = 5150; if (k === "universal") { a.lof1 = 9750; a.lof2 = 10600; a.slof = 11700; } draw(); })),
        a.lnb === "universal" ? h("div", {class: "grid3"}, field("LOF low (MHz)", num(a.lof1, (x) => a.lof1 = x)), field("LOF high (MHz)", num(a.lof2, (x) => a.lof2 = x)), field("Switch (MHz)", num(a.slof, (x) => a.slof = x)))
          : h("div", {class: "grid3"}, field("LOF (MHz)", num(a.lof1, (x) => a.lof1 = x))),
        h("div", {class: "grid2"}, field("DiSEqC port", select([[0, "None"], [1, "1"], [2, "2"], [3, "3"], [4, "4"]], a.diseqc, (x) => a.diseqc = Number(x))),
          field("Stream ID (multistream, 0 = off)", num(a.stream_id, (x) => a.stream_id = x)))),
      h("div", {class: "actions"},
        isNew ? null : h("button", {class: "btn danger", onclick: () => delAdapter(a)}, "Delete"),
        h("a", {class: "btn", href: "#/dvb"}, "Cancel"),
        h("button", {class: "btn primary", onclick: save}, "Save")));
  }
  async function test() {
    result.replaceChildren(h("span", {class: "mute"}, "Tuning (up to 20 s)..."));
    try {
      const r = await post("/api/dvb/test", a);
      if (!r.lock) { result.replaceChildren(h("div", {class: "errbox"}, r.error || "No lock")); return; }
      result.replaceChildren(h("div", {class: "okbox"}, `Locked · ${kbps(r.kbps)}`), sigBar("S", r.stats.signal), sigBar("Q", r.stats.quality), h("div", {class: "small mono mute"}, `ber:${r.stats.ber} unc:${r.stats.unc}`));
    } catch (e) { result.replaceChildren(h("div", {class: "errbox"}, e.message)); }
  }
  async function save() {
    if (!a.name) a.name = `${a.adapter}-${a.freq_mhz}-${a.pol}-${a.symbol_rate}`;
    try {
      const r = await post(isNew ? "/api/dvb/adapters" : `/api/dvb/adapters/${a.id}`, a, isNew ? "POST" : "PUT");
      toast(r.restarted ? `Saved, ${r.restarted} channels restarted` : "Saved"); location.hash = `#/dvb/${isNew ? r.id : a.id}/scan`;
    } catch (e) { toast(e.message, true); }
  }
  draw();
}

// DVB channel scan — the tuner's OWN page (separate from the Input/Split page).
async function pageDVBScan(id) {
  await loadCfg();
  let d = {adapters: []}; try { d = await api("/api/dvb"); } catch {}
  const a = (d.adapters || []).find((x) => String(x.id) === String(id));
  if (!a) { $("view").replaceChildren(h("div", {class: "errbox"}, "Adapter not found. Add it first.")); return; }
  const cards = (CFG.cards || []).filter((c) => c.ipv4);
  const cardOpts = (empty) => [["", empty], ...cards.map((c) => [c.ipv4, `${c.name} · ${c.ipv4}`])];
  const url = "dvb://" + a.id;
  const stt = {out: "udp", first: "udp://239.20.1.1:5000", step: "port", outNic: "", prefix: "", start: true};
  let res = null, sel = new Set(), scanning = false, stopCount = null;
  const rowOut = {}, rowName = {}, det = new Set();
  const outOf = (p) => rowOut[p.program] || stt.out;
  const nameOf = (p) => (rowName[p.program] ?? (p.name || `Program ${p.program}`));
  const existing = (p) => CFG.streams.find((x) => (x.sources || []).some((u) => sourceKey(u) === sourceKey(url)) && x.program === p.program);

  const v = $("view");
  const sig = h("section", {class: "card"}), out = h("section", {class: "card sect"}), list = h("section", {class: "card"}), foot = h("div", {class: "actions"});
  const scanMsg = h("span", {class: "mute"});
  const scanBtn = h("button", {class: "btn primary", onclick: doScan}, "Scan channels");
  v.replaceChildren(h("div", {class: "head"},
    h("div", {}, h("h1", {}, "Tuner " + a.name), h("div", {class: "mute small mono"}, `adapter ${a.adapter} · ${tpLine(a)}`)),
    h("div", {class: "row", style: "gap:8px"}, h("a", {class: "btn", href: "#/dvb"}, "← Tuners"), h("a", {class: "btn", href: `#/dvb/${a.id}`}, "Edit tuner"), scanBtn)),
    sig, out, list, foot);

  function drawSig() {
    const st = a.stats || {};
    sig.replaceChildren(h("div", {class: "row", style: "justify-content:space-between;align-items:center"},
      h("h2", {style: "margin:0"}, "Signal"),
      h("span", {class: "pill " + (st.lock ? "live" : a.open ? "bad" : "mute")}, scanning ? "Tuning..." : st.lock ? "Locked" : a.open ? "No lock" : "Idle")),
      a.stats_ok ? h("div", {style: "margin-top:10px;max-width:520px"}, sigBar("S", st.signal), sigBar("Q", st.quality),
        h("div", {class: "small mono mute"}, `ber:${st.ber} unc:${st.unc}${a.open ? " · " + kbps(a.kbps) : ""}`))
      : h("div", {class: "mute small", style: "margin-top:8px"}, "Press Scan to tune this transponder and read its channels. The signal appears while scanning."),
      a.error ? h("div", {class: "small", style: "color:#fca5a5;margin-top:8px"}, a.error) : null, scanMsg);
  }
  function drawOut() {
    const usesUDP = !res || res.programs.some((p) => sel.has(p.program) && outOf(p) === "udp");
    out.replaceChildren(h("h2", {}, "How to send the channels out"),
      field("Output for all channels (change each one in the list)",
        chips(OUTS.map(([k, l]) => [k, l.replace(/ \(.*\)/, "")]), (k) => stt.out === k, (k) => { stt.out = k; for (const key of Object.keys(rowOut)) delete rowOut[key]; drawOut(); drawList(); }),
        stt.out === "udp" ? "UDP to another server or a multicast network." : "Viewers pull it from this server over HTTP."),
      h("div", {class: "grid2"}, field("Name prefix (optional)", txt(stt.prefix, (x) => stt.prefix = x, {placeholder: "e.g. Sat-"})),
        field(usesUDP ? "Output card" : "Viewers come in through card", select(cardOpts(usesUDP ? "Default route" : "All cards"), stt.outNic, (x) => { stt.outNic = x; drawList(); }))),
      usesUDP ? h("div", {class: "grid2"}, field("First UDP address", txt(stt.first, (x) => { stt.first = x; drawList(); }, {class: "mono"})),
        field("Next channels", chips([["port", "Port +1"], ["ip", "IP +1"]], (k) => stt.step === k, (k) => { stt.step = k; drawList(); }))) : null);
  }
  function outAddr(i) {
    try { const u = stt.first.replace(/^udp:\/\//, ""); const ip = u.slice(0, u.lastIndexOf(":")), port = Number(u.slice(u.lastIndexOf(":") + 1));
      if (stt.step === "ip") { const q = ip.split(".").map(Number); let n = ((q[0] << 24) >>> 0) + (q[1] << 16) + (q[2] << 8) + q[3] + i; return `udp://${[n >>> 24, (n >> 16) & 255, (n >> 8) & 255, n & 255].join(".")}:${port}`; }
      return `udp://${ip}:${port + i}`; } catch { return "?"; }
  }
  function drawList() {
    if (!res) { list.replaceChildren(h("h2", {}, "Channels"), h("div", {class: "mute"}, "Press \"Scan channels\" to read this tuner.")); foot.replaceChildren(); return; }
    const udpOrder = res.programs.filter((p) => sel.has(p.program) && outOf(p) === "udp").map((p) => p.program);
    const allOn = res.programs.length > 0 && res.programs.every((p) => sel.has(p.program));
    const ex = (p) => existing(p);
    const addr = (p) => { const o = outOf(p), base = streamBase("<new id>", stt.outNic);
      if (o === "udp") return outAddr(udpOrder.indexOf(p.program)); if (o === "http_ts") return base + "/index.ts"; if (o === "hls") return base + "/index.m3u8"; return base + "/index.ts + .m3u8"; };
    const tick = (checked, on, title) => h("input", {type: "checkbox", checked, title, onchange: (e) => on(e.target.checked)});
    list.replaceChildren(h("div", {class: "head", style: "margin-bottom:14px"}, h("div", {}, h("h2", {}, `Channels found (${res.programs.length})`), h("div", {class: "small", style: "color:#86efac;margin-top:4px"}, scanSummary(res))),
      h("div", {class: "row", style: "gap:8px"}, h("button", {class: "btn", onclick: () => { res.programs.filter((p) => p.live && !p.scrambled && !ex(p)).forEach((p) => sel.add(p.program)); drawOut(); drawList(); }}, "Select free (new)"),
        h("button", {class: "btn", onclick: () => { sel.clear(); drawOut(); drawList(); }}, "Select none"))),
      h("div", {class: "tablewrap"}, h("table", {class: "t", style: "min-width:1100px"}, h("thead", {}, h("tr", {},
        h("th", {}, tick(allOn, (vv) => { res.programs.forEach((p) => (vv ? sel.add(p.program) : sel.delete(p.program))); drawOut(); drawList(); }, "Select all")),
        ...["Status", "Channel name", "PNR", "Video", "Audio", "Bitrate", "Output", "Address"].map((x) => h("th", {}, x)))),
        h("tbody", {}, res.programs.flatMap((p) => { const on = sel.has(p.program), open = det.has(p.program);
          const rows = [h("tr", {class: on ? "" : "dim"},
            h("td", {}, tick(on, (vv) => { vv ? sel.add(p.program) : sel.delete(p.program); drawOut(); drawList(); })),
            h("td", {}, livePill(p), ex(p) ? h("div", {style: "margin-top:6px"}, h("a", {class: "pill warn", href: `#/stream/${ex(p).id}`}, `Added · #${ex(p).id}`)) : null),
            h("td", {style: "min-width:200px"}, txt(nameOf(p), (x) => { rowName[p.program] = x; }, {placeholder: `Program ${p.program}`}),
              p.provider ? h("div", {class: "sub"}, p.provider) : null,
              h("a", {class: "small", style: "cursor:pointer;color:var(--accent)", onclick: () => { open ? det.delete(p.program) : det.add(p.program); drawList(); }}, open ? "hide details" : "details")),
            h("td", {class: "mono small"}, p.program), h("td", {}, p.video), h("td", {}, p.audio),
            h("td", {}, p.kbps ? kbps(p.kbps) : "-"),
            h("td", {style: "min-width:180px"}, select(OUTS, outOf(p), (x) => { rowOut[p.program] = x; drawOut(); drawList(); }, {disabled: !on})),
            h("td", {class: "mono small"}, on ? addr(p) : h("span", {class: "mute"}, "-")))];
          if (open) rows.push(h("tr", {class: "detrow"}, h("td"), h("td", {colspan: 7}, h("div", {class: "det"}, detailLines(p).map((l) => h("div", {}, l))))));
          return rows;
        })))));
    const chosen = res.programs.filter((p) => sel.has(p.program));
    foot.replaceChildren(
      chosen.length ? h("section", {class: "card", style: "width:100%;margin-bottom:12px"},
        h("h2", {}, `Will be saved (${chosen.length})`),
        h("div", {class: "small mute", style: "margin:-6px 0 10px"}, "Only these channels are created and use bandwidth. Untick any you do not want before saving."),
        h("div", {class: "tablewrap"}, h("table", {class: "t"}, h("thead", {}, h("tr", {}, ["Channel", "PNR", "Output", "Address", ""].map((x) => h("th", {}, x)))),
          h("tbody", {}, chosen.map((p) => h("tr", {}, h("td", {}, nameOf(p)), h("td", {class: "mono small"}, p.program),
            h("td", {class: "small"}, (OUTS.find((o) => o[0] === outOf(p)) || [])[1] || outOf(p)),
            h("td", {class: "mono small"}, addr(p)),
            h("td", {}, h("button", {class: "btn small", onclick: () => { sel.delete(p.program); drawOut(); drawList(); }}, "Remove"))))))))
        : null,
      h("div", {class: "row", style: "width:100%;justify-content:space-between;align-items:center"},
        h("span", {class: "mute"}, `${sel.size} of ${res.programs.length} selected`),
        h("div", {class: "row", style: "gap:10px"},
          h("label", {style: "flex-direction:row;align-items:center;gap:8px"}, h("input", {type: "checkbox", checked: stt.start, onchange: (e) => stt.start = e.target.checked}), "Start them now"),
          h("a", {class: "btn", href: "#/dvb"}, "Cancel"),
          h("button", {class: "btn primary", disabled: !sel.size, onclick: add}, `Save ${sel.size} channels`))));
  }
  async function pollSig() { try { const n = await api("/api/dvb"); const na = (n.adapters || []).find((x) => String(x.id) === String(id)); if (na) { Object.assign(a, na); if (!scanning) drawSig(); } } catch {} }
  async function doScan() {
    scanning = true; scanBtn.disabled = true; drawSig(); stopCount = countdown(scanMsg, 10);
    const poll = setInterval(() => pollSig().then(drawSig), 1500);
    try { res = await post("/api/scan", {url, seconds: 6}); sel = new Set(res.programs.filter((p) => p.live && !p.scrambled && !existing(p)).map((p) => p.program)); }
    catch (e) { list.replaceChildren(h("h2", {}, "Channels"), h("div", {class: "errbox"}, e.message)); toast("Scan failed", true); }
    clearInterval(poll); stopCount(); scanning = false; scanBtn.disabled = false; await pollSig(); drawSig(); drawOut(); drawList();
  }
  async function add() {
    const progs = res.programs.filter((p) => sel.has(p.program)).map((p) => ({program: p.program, name: nameOf(p).trim(), output: outOf(p), force: !!existing(p),
      video_pid: (p.pmt && p.pmt.video && p.pmt.video[0] && p.pmt.video[0].pid) || 0,
      audio_pids: (p.pmt && p.pmt.audio || []).map((e) => e.pid)}));
    try { const r = await post("/api/split", {url, mode: "copy", prefix: stt.prefix, first_output: stt.first, step: stt.step, output_nic: stt.outNic, programs: progs, start: stt.start});
      toast(`${r.created.length} channels added`); location.hash = "#/streams";
    } catch (e) { toast(e.message, true); }
  }
  drawSig(); drawOut(); drawList();
  timer = setInterval(pollSig, 4000);
}
