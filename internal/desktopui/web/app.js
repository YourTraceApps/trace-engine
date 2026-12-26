// Trace Engine's windows on Windows and Linux. Every action goes through
// functions the app binds into this page (window.te_*); the page never
// talks to the network itself. Text from apps and models is always escaped.
"use strict";

const VIEW = window.TE_VIEW || "settings";
const call = (name, ...args) => window["te_" + name](...args);

let S = null;            // last state from the app
let lastJSON = "";
const ui = {
  step: "welcome", neededOllama: false,
  tab: window.TE_TAB || "general",
  use: "chat", query: "", everyone: false, results: null, searching: false, searchError: "",
  link: "", prompt: "", answer: null, asking: false, tryError: "",
  busy: false, error: "",
  // The sheet for a model that runs on your computers together.
  sheet: null,
  // Computers tab: the Add a Computer and Join dialogs.
  add: null,           // { step: "choosing" | "check" | "approving", nearby, computer, code, seq, helloing, helloSeq, error }
  join: false, joinError: "", joinFrom: "", joinSeenOpen: false,
  // Phones and laptops: the Add a Phone or Laptop dialog, and Remove asking first.
  phoneAdd: false, phoneError: "", phoneSeenOpen: false, phoneRemove: null, copied: false,
  qrFor: "", qrSrc: "", qrBusy: false,
};

// An edition built on Trace Engine can add to the Computers tab: a script
// that runs before this one sets window.teExt, and each of its hooks is
// called with te, this page's own helpers. Every hook is optional:
//   ui            more fields for ui
//   top(te)       HTML above "Your computers"
//   rulesSetBy(te) the name of whoever sets this computer's rules, if not its owner
//   rulesNote(te) HTML under the rules
//   removable(te) false when computers are not removed here
//   addButtons(te) HTML in place of the add buttons
//   afterAdd(te)  HTML under the add buttons
//   phones(te)    { managed: HTML in place of Remove, add: false to hide the add button }
//   joinWait(te)  HTML for the Join dialog while it waits, in place of the usual words
//   actions(te)   more actions, by data-act name
const X = window.teExt || {};
Object.assign(ui, X.ui || {});
const hook = (name, ...args) => (typeof X[name] === "function" ? X[name](te, ...args) : undefined);

// ---- helpers -------------------------------------------------------------

const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) =>
  ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const gb = (v) => (v >= 10 ? Math.round(v) : v.toFixed(1)) + " GB";
const sizeOf = (bytes) => gb(bytes / 1e9);
const words = { windows: "this PC", linux: "this computer" };
const here = () => words[S?.os] || "this computer";
const trayWord = () => (S?.os === "windows" ? "system tray, by the clock" : "system tray");

function used(t) {
  if (!t) return "Not used yet";
  const s = (Date.now() - new Date(t).getTime()) / 1000;
  if (s < 60) return "Used just now";
  if (s < 3600) return `Used ${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `Used ${Math.floor(s / 3600)} h ago`;
  return "Used " + new Date(t).toLocaleDateString();
}

const recommended = () => S?.system?.recommended || null;
const choices = () => S?.system?.choices || [];
const installed = () => S?.models || [];
const isInstalled = (name) => installed().some((m) => m.name === name || m.name.startsWith(name + ":"));
const inUse = () => installed().find((m) => m.default) || installed()[0] || null;
const biggerInUse = () => (S?.bigger?.models || []).find((m) => m.name === S.bigger.in_use) || null;
const memory = () => S?.system?.system?.memory_gb || 0;
const downloading = () => (S?.download?.active ? S.download : null);
const tierLabel = (name) => {
  const c = choices().find((x) => x.name === name);
  return c ? `${c.tier} · ${name}` : name;
};

async function act(fn, after) {
  ui.busy = true; ui.error = ""; render();
  try { await fn(); if (after) after(); }
  catch (e) { ui.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
  ui.busy = false;
  await refresh(true);
}

// ---- views -------------------------------------------------------------

function hero(title, sub, icon = true) {
  return `<div class="hero">${icon ? `<img src="${window.TE_ICON}" alt="">` : ""}
    <h1>${esc(title)}</h1><p>${esc(sub)}</p></div>`;
}

function row(label, value, sub) {
  return `<div class="row"><div class="grow"><div class="label">${label}</div>${sub ? `<div class="sub">${sub}</div>` : ""}</div>
    <div class="value">${value}</div></div>`;
}

function errorLine() {
  return ui.error ? `<p class="note warn">${esc(ui.error)}</p>` : "";
}

// Trace Engine's own copy of Ollama: offer it, show it installing, or say
// what went wrong. Nobody has to leave the app.
function engineCard() {
  const e = S?.engine || {};
  const mb = e.download_mb || 0;
  const size = mb >= 1000 ? (mb / 1000).toFixed(1) + " GB" : mb + " MB";
  const stage = { downloading: "Downloading", checking: "Checking it's genuine", unpacking: "Unpacking" }[e.stage] || "Starting";
  if (e.active) {
    return `<div class="group"><div class="row"><div class="grow"><div class="label">Setting up the AI engine</div>
      <div class="progress"><div style="width:${Math.max(2, e.percent || 0)}%"></div></div>
      <div class="sub">${e.stage === "downloading" ? Math.round(e.percent || 0) + "% · " : ""}${stage}</div></div></div></div>`;
  }
  if (e.installed && !S.status?.ollama?.ok) {
    return `<div class="group"><div class="row"><div class="grow"><span class="spinner"></span>Starting the AI engine…</div></div></div>`;
  }
  return `<div class="group"><div class="row"><div class="grow"><div class="label">AI engine</div>
      <div class="sub">A one-time download of about ${size}, straight from its publisher, checked before it's used.</div></div>
      <button class="primary" data-act="installEngine">Set Up · ${size}</button></div></div>
    ${e.error ? `<p class="note warn">${esc(e.error)}</p>` : ""}
    <p class="note">Already use Ollama? Open it, and Trace Engine uses yours instead.</p>`;
}

function downloadCard() {
  const d = downloading();
  if (d) {
    return `<div class="group-title">Downloading</div><div class="group"><div class="row"><div class="grow">
      <div class="label">${esc(d.model)}</div>
      <div class="progress"><div style="width:${Math.max(2, d.percent)}%"></div></div>
      <div class="sub">${Math.round(d.percent)}% · ${esc(d.status)} · it carries on if you close this window</div></div>
      <button data-act="cancelDownload">Cancel</button></div></div>`;
  }
  if (S?.download?.queued) {
    return `<div class="group-title">Waiting</div><div class="group"><div class="row"><div class="grow">
      <div class="label">${esc(S.download.queued)}</div>
      <div class="sub">Downloads as soon as the AI engine is ready. You don't need to wait here.</div></div>
      <button data-act="cancelDownload">Cancel</button></div></div>`;
  }
  if (S?.download?.error) return `<p class="note warn">${esc(S.download.error)}</p>`;
  return "";
}

// Setup: Welcome, Ollama (only if needed), the recommended model, Ready.

function setupSteps() {
  return ["welcome", ...(ui.neededOllama ? ["ollama"] : []), "model", "ready"];
}

function viewSetup() {
  if (!S || !S.gateway_up) {
    return `<div class="window">${hero("Starting Trace Engine…", "One moment.")}</div>`;
  }
  const ok = S.status?.ollama?.ok;
  if (ui.step === "ollama" && ok) ui.step = "model";
  const rec = recommended();
  let body = "", primary = "", back = ui.step !== "welcome" && ui.step !== "ready";

  if (ui.step === "welcome") {
    const sys = S.system?.system;
    body = hero("Welcome to Trace Engine", `Let apps you approve use AI that runs on ${here()}. Nothing they send leaves it.`) +
      `<div class="group">
        ${row(S.os === "windows" ? "This PC" : "This computer", sys ? `${esc(sys.chip || "Processor")} · ${sys.memory_gb} GB memory` : "Checking…")}
        ${row("Room for", rec ? (rec.tier === "Strong" ? "A strong model" : rec.tier === "Light" ? "A small, quick model" : "A good all-round model") : "Less than a good model needs")}
        ${row("Your prompts", `Stay on ${here()}`)}
      </div>`;
    primary = `<button class="primary" data-act="next">Continue</button>`;
  } else if (ui.step === "ollama") {
    body = hero("Set Up the AI Engine", `Trace Engine runs models with a free AI engine that also stays on ${here()}. It's set up for you, here.`) +
      engineCard() + (S.engine?.active ? `<p class="note">You can continue: it carries on in the background.</p>` : "");
    primary = S.engine?.active || S.engine?.installed
      ? `<button class="primary" data-act="next">Continue</button>`
      : `<button data-act="next">Set Up Later</button>`;
  } else if (ui.step === "model") {
    if (!rec) {
      body = hero("Not Enough Memory", `${here()[0].toUpperCase() + here().slice(1)} has ${memory()} GB of memory, which is less than a good model needs.`);
      primary = `<button class="primary" data-act="finish">Close</button>`;
    } else {
      const have = isInstalled(rec.name);
      const d = downloading();
      body = hero("We Recommend This Model",
        `It suits ${here()}${have ? ", and it's already installed" : ""}. You can add others or switch any time in Settings.`, false) +
        `<div class="group"><div class="row"><div class="tile">AI</div><div class="grow">
          <div class="label">${esc(rec.tier)} · ${esc(rec.name)}<span class="badge good">Suits ${esc(here())}</span></div>
          <div class="sub">${esc(rec.note)}</div></div>
          <div class="value">${have ? "Installed" : "About " + gb(rec.size_gb)}</div></div></div>` + downloadCard();
      const queued = S.download?.queued;
      primary = have || d || queued
        ? `<button class="primary" data-act="next">Continue</button>`
        : `<button class="primary" data-act="downloadRec" ${ui.busy ? "disabled" : ""}>Download · ${gb(rec.size_gb)}</button>`;
    }
  } else {
    const d = downloading();
    body = hero("You're All Set", d ? `Your model is still downloading. You can close this; the tray menu shows its progress.`
      : `Trace Engine is running in the ${trayWord()}.`) +
      `<div class="group">
        ${d ? row("Still downloading", esc(d.model)) : ""}
        ${row("Find it in the tray", "The Trace loop icon")}
        ${row("Connect an app", "Use its Connect Trace button")}
        ${row("Change anything later", "Tray menu › Settings")}
      </div>`;
    primary = `<button class="primary" data-act="finish">Done</button>`;
  }
  const steps = setupSteps();
  return `<div class="window"><div class="scroll">${body}${errorLine()}</div>
    <div class="footer"><span class="step">Step ${steps.indexOf(ui.step) + 1} of ${steps.length}</span>
    ${back ? `<button data-act="back">Back</button>` : ""}${primary}</div></div>`;
}

// Settings: General, Models, Apps.

function viewSettings() {
  const tabs = [["general", "General"], ["models", "Models"], ["apps", "Apps"], ["computers", "Computers"]];
  let body = "";
  if (!S || !S.gateway_up) body = `<p class="note">Trace Engine isn't running. Start it from the tray menu.</p>`;
  else if (ui.tab === "general") body = tabGeneral();
  else if (ui.tab === "models") body = tabModels();
  else if (ui.tab === "computers") body = tabComputers();
  else body = tabApps();
  return `<div class="window"><div class="tabs">${tabs.map(([k, t]) =>
    `<button data-tab="${k}" class="${ui.tab === k ? "on" : ""}">${t}${k === "apps" && S?.pending?.length ? ` (${S.pending.length})` : ""}</button>`).join("")}</div>
    <div class="scroll">${body}${errorLine()}</div>${ui.tab === "computers" ? computerDialogs() : ""}${ui.tab === "models" && ui.sheet ? togetherSheet() : ""}</div>`;
}

function tabGeneral() {
  const st = S.status?.ollama;
  const sys = S.system?.system;
  return `<div class="group-title">Startup</div><div class="group">
      <div class="row"><div class="grow"><div class="label">Open at login</div>
        <div class="sub">Apps you connect only work while Trace Engine runs.</div></div>
        <label class="switch"><input type="checkbox" data-act="login" ${S.open_at_login ? "checked" : ""}><span></span></label></div>
    </div>
    <div class="group-title">Status</div><div class="group">
      ${st?.ok ? row("AI engine", `<span class="badge good">Running</span>`)
        : `<div class="row"><div class="grow"><div class="label">AI engine</div><div class="sub warn">${esc(
            { ollama_not_installed: "Not installed", ollama_not_running: "Installed but not running", ollama_too_old: "Too old, needs an update" }[st?.code] || "Not ready")}</div></div>
            ${S.engine?.active ? `<span class="sub">Setting up… ${Math.round(S.engine.percent || 0)}%</span>` : `<button data-act="installEngine">Set Up</button>`}</div>`}
      ${row("Model in use", esc(biggerInUse()?.title || inUse()?.name || "None yet"))}
      ${sys ? row(S.os === "windows" ? "This PC" : "This computer", `${esc(sys.chip || "Processor")} · ${sys.memory_gb} GB memory`) : ""}
      ${row("Version", esc(S.version))}
    </div>
    <div class="group-title">Setup</div><div class="group"><div class="row"><div class="grow">
      <div class="label">Run setup again</div><div class="sub">Walks through the first-run steps again. Nothing is removed.</div></div>
      <button data-act="rerunSetup">Run Setup…</button></div></div>`;
}

// Where a model runs and how fast it answers. Member names come from other
// computers, so they are escaped. "none" and unknown models show nothing.
const whereOf = (name) => (S?.where || []).find((w) => w.name === name) || null;
function whereLine(name) {
  const w = whereOf(name);
  if (!w) return "";
  let head;
  if (w.where === "here") head = "Runs on this computer";
  else if (w.where === "member" && w.member) head = `Runs on ${esc(w.member)}`;
  else if (w.where === "together") head = `Runs on your computers together${w.beta ? ` <span class="badge plain">Beta</span>` : ""}`;
  else return "";
  const n = Math.round(Number(w.words_per_second));
  return n > 0 ? `${head} · about ${n} ${n === 1 ? "word" : "words"} a second` : head;
}

// A model that runs on your computers together asks first, with its speed.
function confirmWhere(name, go) {
  const w = whereOf(name);
  if (w && w.where === "together") { ui.sheet = { words: Math.max(1, Math.round(Number(w.words_per_second))), go }; render(); return; }
  go();
}

function togetherSheet() {
  return `<div class="overlay"><div class="dialog"><h2>Runs on your computers together</h2>
    <p style="margin:0">Answers come at about ${esc(ui.sheet.words)} ${ui.sheet.words === 1 ? "word" : "words"} a second. Your computers share the work while their owners' settings allow it.</p>
    <div class="actions"><button data-act="sheetCancel">Cancel</button>
    <button class="primary" data-act="sheetUse">Use It</button></div></div></div>`;
}

// Models too big for memory, which this computer runs with its storage's
// help. Nothing is downloaded before a button here is pressed.
const bigger = () => S?.bigger || null;
const biggerWords = (m) => `about ${Math.max(1, Math.round(Number(m.words_per_second)))} ${Math.round(Number(m.words_per_second)) <= 1 ? "word" : "words"} a second`;
const biggerBusy = () => !!(bigger()?.stage || bigger()?.downloading);

function biggerSection() {
  const b = bigger();
  if (!b?.supported) return "";
  const progress = (title, pct, sub) => `<div class="row"><div class="grow"><div class="label">${esc(title)}</div>
      <div class="progress"><div style="width:${Math.max(2, Number(pct) || 0)}%"></div></div>
      <div class="sub">${sub}</div></div><button data-act="cancelBigger">Cancel</button></div>`;
  const rows = [];
  const models = b.models || [];
  if (b.stage) rows.push(progress(`Checking ${here()}`, b.percent, b.stage === "downloading" ? `${Math.round(b.percent)}% · it carries on if you close this window` : "Finding the models that suit it. This takes a few minutes."));
  for (const m of models) {
    const using = m.name === b.in_use;
    if (m.name === b.downloading) { rows.push(progress(m.title, b.download_percent, `${Math.round(b.download_percent)}% of ${sizeOf(m.size_bytes)} · it carries on if you close this window`)); continue; }
    rows.push(`<div class="row"><div class="grow"><div class="label">${esc(m.title)}${using ? ` <span class="badge good">In use</span>` : ""}</div>
      <div class="sub">Runs on this computer · ${biggerWords(m)}</div>${m.license_url ? `<div class="sub">Check the licence before commercial use. <a href="#" data-act="openLink" data-url="${esc(m.license_url)}">Read it</a></div>` : ""}</div>
      ${m.installed ? `${using ? "" : `<button data-act="useBigger" data-name="${esc(m.name)}">Use</button>`}<button class="icon danger" title="Remove" data-act="deleteBigger" data-name="${esc(m.name)}" data-title="${esc(m.title)}">Remove</button>`
        : `<button data-act="getBigger" data-name="${esc(m.name)}" ${biggerBusy() ? "disabled" : ""}>Get · ${sizeOf(m.size_bytes)}</button>`}</div>`);
  }
  if (!b.stage && !b.ready) rows.push(`<div class="row"><div class="grow"><div class="label">See what ${esc(here())} can run</div>
      <div class="sub">Models larger than its memory, using its storage too. Downloads about ${esc(b.setup_mb)} MB first.</div></div>
      <button data-act="checkBigger">Check</button></div>`);
  if (b.ready && !models.length && !b.stage) rows.push(`<div class="row muted">The models above are the best match for ${esc(here())}.</div>`);
  return `<div class="group-title">Bigger models</div><div class="group">${rows.join("")}</div>${b.error ? `<p class="note warn">${esc(b.error)}</p>` : ""}`;
}

function tabModels() {
  if (!S.status?.ollama?.ok) {
    return `<div class="group-title">AI engine</div>` + engineCard() + biggerSection();
  }
  const ms = installed();
  const cur = inUse();
  const mem = memory();
  const more = choices().filter((c) => !isInstalled(c.name));
  let out = "";
  if (ms.length) {
    const note = choices().find((c) => c.name === cur?.name)?.note;
    out += `<div class="group-title">Model in use</div><div class="group"><div class="row"><div class="grow">
        <select data-act="setDefault" style="width:100%">${(bigger()?.models || []).filter((m) => m.installed).map((m) =>
          `<option value="${esc(m.name)}" ${m.name === bigger().in_use ? "selected" : ""}>${esc(m.title)}</option>`).join("")}${ms.map((m) =>
          `<option value="${esc(m.name)}" ${!bigger()?.in_use && m.name === cur?.name ? "selected" : ""}>${esc(tierLabel(m.name))}</option>`).join("")}</select>
      </div></div></div>
      <p class="note">${esc([bigger()?.in_use ? "" : note, "Apps get this one unless they ask for another."].filter(Boolean).join(" "))}</p>
      <div class="group-title">On ${esc(here())}</div><div class="group">${ms.map((m) =>
        `<div class="row"><div class="grow">${esc(m.name)}${whereLine(m.name) ? `<div class="sub">${whereLine(m.name)}</div>` : ""}</div><div class="value">${sizeOf(m.size_bytes)}</div>
          <button class="icon danger" title="Remove" data-act="deleteModel" data-name="${esc(m.name)}">Remove</button></div>`).join("")}</div>`;
  }
  out += downloadCard();
  if (more.length) {
    out += `<div class="group-title">Get more</div><div class="group">${more.map((c) => {
      const fits = !mem || mem >= c.min_memory_gb;
      return `<div class="row" style="${fits ? "" : "opacity:.5"}"><div class="grow"><div class="label">${esc(c.tier)} · ${esc(c.name)}
        ${c.name === recommended()?.name ? `<span class="badge good">Suits ${esc(here())}</span>` : ""}</div>
        <div class="sub">${esc(c.note)}</div>${whereLine(c.name) ? `<div class="sub">${whereLine(c.name)}</div>` : ""}</div>
        <button data-act="get" data-name="${esc(c.name)}" ${!fits || downloading() ? "disabled" : ""}>Get · ${gb(c.size_gb)}</button></div>`;
    }).join("")}</div>`;
  }
  out += biggerSection();
  const uses = [["chat", "Everyday chat"], ["coding", "Coding"], ["reasoning", "Reasoning"], ["images", "Images"]];
  const results = ui.searching ? `<p class="note"><span class="spinner"></span>Searching…</p>`
    : ui.searchError ? `<p class="note warn">${esc(ui.searchError)}</p>`
    : ui.results ? `<div class="group">${ui.results.length ? ui.results.map((r) => `<div class="row"><div class="grow">
        <div class="label">${esc(r.title)}${r.fits ? `<span class="badge good">Fits ${esc(here())}</span>` : r.params_b ? `<span class="badge plain">Too big</span>` : ""}${r.trusted ? "" : `<span class="badge plain">Unchecked</span>`}</div>
        <div class="sub">${esc(r.publisher)}${r.params_b ? ` · ${r.params_b.toFixed(1)}B · about ${gb(r.approx_gb)}` : ""} · ${r.downloads.toLocaleString()} downloads</div></div>
        <button data-act="get" data-name="${esc(r.pull_name)}" ${!r.fits || downloading() ? "disabled" : ""}>Get</button></div>`).join("")
        : `<div class="row muted">Nothing found.</div>`}</div>` : "";
  out += `<details class="advanced" ${ui.advancedOpen ? "open" : ""} data-act="advanced"><summary>Advanced</summary><div class="inner">
      <div class="label">What will you use it for?</div>
      <div class="segmented">${uses.map(([k, t]) => `<button data-use="${k}" class="${ui.use === k ? "on" : ""}">${t}</button>`).join("")}</div>
      <div class="inline"><input type="text" id="query" placeholder="Or search Hugging Face: llama, gemma, mistral…" value="${esc(ui.query)}">
        <button data-act="search">Search</button></div>
      <label class="inline muted"><input type="checkbox" data-act="everyone" ${ui.everyone ? "checked" : ""}> Include every publisher (not checked by Trace)</label>
      ${results}
      <div class="label" style="margin-top:6px">Add by name or link</div>
      <div class="inline"><input type="text" id="link" placeholder="Paste a Hugging Face or Ollama link, or a name" value="${esc(ui.link)}">
        <button data-act="addLink">Download</button></div>
      <p class="note">Searching sends only your search words to Hugging Face. Your prompts never leave ${esc(here())}.</p>
    </div></details>`;
  return out;
}

function tabApps() {
  let out = "";
  if (S.pending.length) {
    out += `<div class="group-title">Waiting for approval</div><div class="group">${S.pending.map((p) =>
      `<div class="row"><div class="grow"><div class="label">${esc(p.app_name)}</div><div class="sub">Code ${esc(p.user_code)}</div></div>
        <button data-act="deny" data-code="${esc(p.user_code)}">Deny</button>
        <button class="primary" data-act="approve" data-code="${esc(p.user_code)}">Approve</button></div>`).join("")}</div>`;
  }
  out += `<div class="group-title">Connected</div><div class="group">${S.apps.length ? S.apps.map((a) =>
      `<div class="row"><div class="tile">${esc((a.app_name || "?")[0].toUpperCase())}</div>
        <div class="grow"><div class="label">${esc(a.app_name)}</div><div class="sub">${used(a.last_used_at)}</div></div>
        ${String(a.id).startsWith("phone:") ? "" : `<label class="muted"><input type="checkbox" data-act="appJobs" data-id="${esc(a.id)}" ${a.jobs ? "checked" : ""}> Can run jobs</label>`}
        <button class="danger" data-act="revoke" data-id="${esc(a.id)}" data-name="${esc(a.app_name)}">Remove</button></div>`).join("")
      : `<div class="row muted">No apps yet. An app asks to connect with its Connect Trace button, and you approve it.</div>`}</div>
    <p class="note">Removing an app cuts it off at once. It can ask to connect again.</p>`;
  return out;
}


// Computers: this computer, the ones working with it, and the two ways to
// pair. Names come from other computers on the network, so every one is
// escaped.

const pool = () => S?.pool || null;

// Why a computer isn't taking work, by the codes the gateway sends. A code
// not listed here shows nothing.
const memberWhy = { in_use: "In use", on_battery: "On battery", paused: "Paused", off: "Sharing off", rules_not_read: "Starting" };

function memberState(st) {
  if (st.away) return "Away";
  let text = Object.hasOwn(memberWhy, st.why) ? memberWhy[st.why]
    : st.sharing === false ? "Not sharing right now"
    : st.busy > 0 ? "Ready · Answering" : "Ready";
  const f = st.fetching;
  if (f && typeof f.percent === "number") text += ` · Downloading · ${Math.round(f.percent)}%`;
  return text;
}

// What this computer shares. Shown once it is in a group; each switch saves
// at once.
function sharesSection() {
  const p = pool();
  if (!p || !(p.members || []).length) return "";
  const r = p.rules || {}, now = p.sharing_now || {};
  // Rules someone else sets are shown, not changed here, except pausing.
  const setName = hook("rulesSetBy");
  const setBy = !!setName;
  const off = setBy ? " disabled" : "";
  const sw = (key, on) => `<label class="switch"><input type="checkbox" data-act="rule" data-key="${key}" ${on ? "checked" : ""}${off}><span></span></label>`;
  const row = (title, sub, ctl) => `<div class="row"><div class="grow"><div class="label">${title}</div><div class="sub">${sub}</div></div>${ctl}</div>`;
  const rows = [
    row("Share this computer with your other computers", "Off: this computer can still ask your other computers, but does no work for them.", sw("share", r.share)),
    row("Only when I'm not using it", p.idle_known === false ? "On this computer, sharing waits while this is on."
      : "No typing or pointer movement for a few minutes, and no full-screen app in front.", sw("only_idle", r.only_idle)),
  ];
  if (p.laptop) rows.push(`<div class="row"><div class="grow"><div class="label">Not on battery</div></div>${sw("not_on_battery", r.not_on_battery)}</div>`);
  rows.push(`<div class="row"><div class="grow"><div class="label">Use at most</div></div>
    <select data-act="rulePct"${off}>${[25, 50, 75, 90].map((n) => `<option value="${n}" ${r.max_memory_pct === n ? "selected" : ""}>${n}% of memory</option>`).join("")}</select></div>`);
  rows.push(row("Run jobs for your other computers", "They can give this computer programs to run. Each runs sealed off: it can't see your files or the network.",
    `<label class="switch"><input type="checkbox" data-act="jobs" ${p.jobs ? "checked" : ""}${off}><span></span></label>`));
  let status = "";
  if (now.ok) status = "Sharing now";
  else if (now.why === "in_use") status = "Waiting until you're away";
  else if (now.why === "on_battery") status = "Waiting for power";
  else if (now.why === "off") status = "Sharing is off";
  else if (now.why === "paused") {
    const t = r.paused_until ? new Date(r.paused_until) : null;
    const when = t && !isNaN(t) ? " until " + t.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) : "";
    status = `Paused${esc(when)}`;
  }
  const pauseButton = now.why === "paused" ? `<button data-act="resumeSharing">Resume</button>`
    : setBy ? `<button data-act="pauseSharing">Pause Sharing for an Hour</button>` : "";
  if (status || pauseButton) rows.push(`<div class="row"><div class="grow muted">${status}</div>${pauseButton}</div>`);
  const note = setBy ? `<p class="note">Set by ${esc(setName)}</p>` : hook("rulesNote") || "";
  return `<div class="group-title">What this computer shares</div>${setBy ? note : ""}<div class="group">${rows.join("")}</div>${setBy ? "" : note}`;
}

// The note while another model stands in for the one chosen: that one
// needs more of the person's computers than are helping now, or is away.
function fallbackNote(fb) {
  return fb.why === "combine"
    ? `${esc(fb.asked)} needs more of your computers right now, so answers use ${esc(fb.using)}.`
    : `Answers use ${esc(fb.using)} while ${esc(fb.asked)} is away.`;
}

const computerIcon = `<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M12 16v4M8 20h8"/></svg>`;

// What a computer brings: its memory and graphics card.
const brings = (c) => c?.hardware ? `<div class="sub">${esc(c.hardware)}</div>` : "";

function tabComputers() {
  const members = pool()?.members || [];
  const removable = hook("removable") !== false;
  const rows = [`<div class="row"><div class="tile">${computerIcon}</div><div class="grow"><div class="label">This computer</div>
      ${pool()?.self?.name ? `<div class="sub">${esc(pool().self.name)}</div>` : ""}${brings(pool()?.self)}</div></div>`]
    .concat(members.map((m) => `<div class="row wrap"><div class="tile">${computerIcon}</div><div class="grow"><div class="label">${esc(m.name)}</div>${brings(m.status)}</div>
      ${m.status ? `<span class="muted">${memberState(m.status)}</span>` : ""}
      ${removable ? `<button class="danger" data-act="removeComputer" data-id="${esc(m.id)}">Remove</button>` : ""}</div>`));
  if (!members.length) rows.push(`<div class="row muted">Use your other computers too.</div>`);
  const last = pool()?.last_answer, fb = pool()?.fallback;
  const notes = !members.length ? "" : (last && last.by ? `<p class="note">Last answer: ${esc(last.by)}</p>` : "") +
    (fb && fb.asked && fb.using ? `<p class="note">${fallbackNote(fb)}</p>` : "");
  return `${hook("top") || ""}<div class="group-title">Your computers</div><div class="group">${rows.join("")}</div>${notes}${sharesSection()}
    ${addButtons()}${phonesSection()}`;
}

// The add buttons.
function addButtons() {
  const own = hook("addButtons");
  if (typeof own === "string") return own;
  return `<div class="inline" style="margin-top:14px">
      <button data-act="beginAdd">Add a Computer…</button>
      <button data-act="beginJoin">Join Your Other Computers…</button></div>` + (hook("afterAdd") || "");
}

// Phones and laptops running Trace Chat. Names come from the phones, so
// they are escaped.
function phonesSection() {
  const phones = pool()?.phones || [];
  const own = hook("phones") || {};
  const managed = own.managed || "";
  const rows = phones.length
    ? phones.map((ph) => `<div class="row"><div class="tile">TC</div><div class="grow"><div class="label">${esc(ph.name)}</div>
        <div class="sub">Added on ${esc(ph.added_by)}</div></div>
        ${managed || `<button class="danger" data-act="askRemovePhone" data-id="${esc(ph.id)}" data-name="${esc(ph.name)}">Remove</button>`}</div>`)
    : [`<div class="row muted">Ask your computers from your phone or laptop, with Trace Chat.</div>`];
  return `<div class="group-title" style="margin-top:18px">Phones and laptops</div><div class="group">${rows.join("")}</div>` +
    (own.add === false ? "" : `<div class="inline" style="margin-top:14px"><button data-act="beginPhone">Add a Phone or Laptop…</button></div>`);
}

// A link with no address in it can't be reached by a phone: this computer
// has no private network connection.
const hasAddress = (u) => /[?&]a=/.test(String(u || ""));

// Draws the QR code for the link once per link. The link itself is never
// put on the page as text.
function ensureQR(link) {
  if (!link || ui.qrFor === link || ui.qrBusy) return;
  ui.qrBusy = true;
  call("phoneQR", link).then((src) => { ui.qrFor = link; ui.qrSrc = src; }, () => { ui.qrFor = link; ui.qrSrc = ""; })
    .finally(() => { ui.qrBusy = false; render(); });
}

// Where the phone dialog is, from what the gateway says.
function phoneStep() {
  const pp = pool()?.phone_pairing;
  if (!pp) return { step: "waiting" };
  if (pp.phone_id) return { step: "done", name: pp.phone_name };
  if (pp.open) {
    if (pp.code) return { step: pp.allowed ? "allowing" : "check", name: pp.phone_name, code: pp.code };
    return { step: "scan", url: pp.url };
  }
  return { step: ui.phoneSeenOpen ? "stopped" : "waiting" };
}

function phoneDialog() {
  const j = phoneStep();
  let body = `<h2>Add a Phone or Laptop</h2>`, buttons = "";
  if (j.step === "scan") {
    if (hasAddress(j.url)) {
      ensureQR(j.url);
      body += (ui.qrFor === j.url && ui.qrSrc
        ? `<div style="text-align:center"><img alt="" src="${esc(ui.qrSrc)}" style="width:220px;height:220px;image-rendering:pixelated;background:#fff;border-radius:6px"></div>`
        : spin("Making the code…")) +
        `<p style="margin:0;text-align:center">Scan this with Trace Chat on your phone.</p>
        <p class="note" style="margin:0;text-align:center">This code works once, for 5 minutes.</p>`;
      buttons = `<button data-act="endPhone">Cancel</button><button data-act="copyPhoneLink">${ui.copied ? "Copied" : "Copy Link"}</button>`;
    } else {
      body += `<p style="margin:0">Connect this computer to Wi-Fi to add a phone or laptop.</p>`;
      buttons = `<button data-act="endPhone">Close</button>`;
    }
  } else if (j.step === "check" || j.step === "allowing") {
    // Allow carries the code on screen now; it is what gets allowed.
    body += `<p style="margin:0">Check that <b>${esc(j.name)}</b> shows <b>${esc(j.code)}</b>.</p>${codeBox(j.code)}`;
    if (j.step === "allowing") body += spin(`Waiting for ${esc(j.name)}…`);
    buttons = `<button data-act="rejectPhone">Doesn't Match</button>
      <button class="primary" data-act="allowPhone" data-code="${esc(j.code)}" ${j.step === "allowing" ? "disabled" : ""}>Allow</button>`;
  } else if (j.step === "done") {
    body += `<p style="margin:0"><span class="badge good">✓</span> ${esc(j.name)} is connected. It can ask any of your computers that are awake.</p>`;
    buttons = `<button class="primary" data-act="endPhone">Done</button>`;
  } else if (j.step === "stopped") {
    body += `<p class="note" style="margin:0">This code stopped working. Close this and choose Add a Phone or Laptop again.</p>`;
    buttons = `<button data-act="endPhone">Close</button>`;
  } else {
    body += spin("Getting a code ready…");
    buttons = `<button data-act="endPhone">Cancel</button>`;
  }
  if (ui.phoneError) body += `<p class="note warn" style="margin:0">${esc(ui.phoneError)}</p>`;
  return `<div class="overlay"><div class="dialog" data-step="${j.step}">${body}<div class="actions">${buttons}</div></div></div>`;
}

function removePhoneDialog() {
  const r = ui.phoneRemove;
  return `<div class="overlay"><div class="dialog"><h2>Remove ${esc(r.name)}?</h2>
    <p style="margin:0">It will need to scan a new code to ask your computers again.</p>
    <div class="actions"><button data-act="cancelRemovePhone">Cancel</button>
    <button class="danger" data-act="removePhone" data-id="${esc(r.id)}">Remove</button></div></div></div>`;
}

const codeBox = (code) => `<div class="group"><div class="code selectable">${esc(code)}</div></div>`;
const spin = (text) => `<p class="note" style="margin:0"><span class="spinner"></span>${text}</p>`;

function addDialog() {
  const a = ui.add;
  let body = "", buttons = `<button data-act="cancelAdd">Cancel</button>`;
  if (a.step === "choosing") {
    body = `<h2>Add a Computer</h2>` + (a.nearby.length
      ? `<div class="group">${a.nearby.map((c) => `<button class="pick" data-act="choose" data-id="${esc(c.id)}" data-name="${esc(c.name)}" ${a.helloing ? "disabled" : ""}>
          <span class="tile">PC</span><span class="grow">${esc(c.name)}</span><span class="muted">›</span></button>`).join("")}</div>`
      : spin("Looking for computers that are waiting. On the other computer, open Settings › Computers and choose Join Your Other Computers."));
    if (a.helloing && a.choosing) body += spin(`Asking ${esc(a.choosing.name)} for a code…`);
  } else {
    body = `<h2>Add a Computer</h2><p style="margin:0">Check that <b>${esc(a.computer.name)}</b> shows <b>${esc(a.code)}</b>.</p>${codeBox(a.code)}`;
    if (a.step === "approving") body += spin(`Waiting for ${esc(a.computer.name)} to confirm…`);
    else buttons += `<button class="primary" data-act="approveComputer">Approve</button>`;
  }
  if (a.error) body += `<p class="note warn" style="margin:0">${esc(a.error)}</p>`;
  return `<div class="overlay"><div class="dialog">${body}<div class="actions">${buttons}</div></div></div>`;
}

// Where the join dialog is, from what the gateway says.
function joinStep() {
  const j = pool()?.join;
  if (!j) return { step: "waiting" };
  const from = ui.joinFrom || pool()?.members?.[pool().members.length - 1]?.name || "Your other computer";
  if (j.joined) return { step: "joined", from };
  if (j.open) {
    if (j.code) return j.confirmed ? { step: "finishing", from } : { step: "match", from, code: j.code };
    return { step: "waiting" };
  }
  return { step: ui.joinSeenOpen ? "stopped" : "waiting" };
}

function joinDialog() {
  const j = joinStep();
  let body = `<h2>Join Your Other Computers</h2>`, buttons = "";
  if (j.step === "waiting") {
    const own = hook("joinWait");
    body += typeof own === "string" ? own
      : spin("On one of your other computers, open Settings › Computers and choose Add a Computer.");
    buttons = `<button data-act="endJoin">Cancel</button>`;
  } else if (j.step === "match") {
    // The Yes button carries the code on screen now; it is what gets confirmed.
    body += codeBox(j.code) + `<p style="margin:0">Does <b>${esc(j.from)}</b> show this code?</p>`;
    buttons = `<button data-act="endJoin">Cancel</button><button data-act="rejectCode">No</button>
      <button class="primary" data-act="confirmCode" data-code="${esc(j.code)}">Yes, It Matches</button>`;
  } else if (j.step === "finishing") {
    body += spin(`Waiting for ${esc(j.from)} to finish…`);
    buttons = `<button data-act="endJoin">Cancel</button>`;
  } else if (j.step === "joined") {
    body += `<p style="margin:0"><span class="badge good">✓</span> Joined. ${esc(j.from)} and this computer are now working together.</p>`;
    buttons = `<button class="primary" data-act="endJoin">Done</button>`;
  } else {
    const jm = pool()?.join;
    body += jm && jm.error && jm.message ? `<p class="note warn" style="margin:0">${esc(jm.message)}</p>`
      : `<p class="note" style="margin:0">This computer stopped waiting. Close this and choose Join Your Other Computers again.</p>`;
    buttons = `<button data-act="endJoin">Close</button>`;
  }
  if (ui.joinError) body += `<p class="note warn" style="margin:0">${esc(ui.joinError)}</p>`;
  return `<div class="overlay"><div class="dialog" data-step="${j.step}">${body}<div class="actions">${buttons}</div></div></div>`;
}

function computerDialogs() {
  return (ui.add ? addDialog() : "") + (ui.join ? joinDialog() : "") +
    (ui.phoneAdd ? phoneDialog() : "") + (ui.phoneRemove ? removePhoneDialog() : "");
}

// Called after each state read: remember who is adding this computer, and
// react when an approval that was running ends.
function trackPool() {
  const j = pool()?.join;
  if (j) {
    if (j.from_name) ui.joinFrom = j.from_name;
    if (j.open) ui.joinSeenOpen = true;
  }
  if (pool()?.phone_pairing?.open) ui.phoneSeenOpen = true;
  const a = ui.add;
  if (a && a.helloing && a.helloSeq > 0 && S?.hello?.seq === a.helloSeq && !S.hello.active) {
    a.helloing = false;
    if (S.hello.error) a.error = S.hello.error;
    else if (S.hello.code) { a.computer = a.choosing; a.code = S.hello.code; a.step = "check"; }
    a.choosing = null;
  }
  if (a && a.step === "approving" && a.seq > 0 && S?.approving?.seq === a.seq && !S.approving.active) {
    if (S.approving.error) { a.error = S.approving.error; a.step = "choosing"; a.computer = null; }
    else { ui.add = null; call("stopNearby"); }
  }
}

// The app looks for computers in the background (startNearby); this only
// reads what it has found, one read at a time.
let nearbyInFlight = false;
async function pollNearby() {
  const a = ui.add;
  if (!a || a.step !== "choosing" || nearbyInFlight) return;
  nearbyInFlight = true;
  try {
    const list = await call("nearby");
    if (ui.add === a && a.step === "choosing" && JSON.stringify(list) !== JSON.stringify(a.nearby)) { a.nearby = list || []; render(); }
  } catch { /* keep what is showing */ }
  finally { nearbyInFlight = false; }
}

// Approval: one request at a time.

function viewApprove() {
  const p = S?.pending?.[0];
  if (!p) {
    setTimeout(() => call("closeWindow"), 600);
    return `<div class="window">${hero("Nothing is waiting", "This window will close.")}</div>`;
  }
  return `<div class="window"><div class="scroll">
    <div class="hero"><h1>“${esc(p.app_name)}” wants to use Trace Engine</h1>
      <p>Unverified app. Check it shows the same code before you approve.</p></div>
    <div class="group"><div class="code selectable">${esc(p.user_code)}</div></div>
    <ul class="points"><li>Can use the AI models on ${esc(here())}</li>
      <li class="no">Nothing it sends leaves your own computers</li>
      <li class="no">Can't see other apps' conversations</li></ul>
    ${p.replaces ? `<p class="note">${esc(p.app_name)} is already connected. Approving replaces that connection.</p>` : ""}
    ${errorLine()}</div>
    <div class="footer"><span class="step">${S.pending.length > 1 ? `${S.pending.length - 1} more waiting` : ""}</span>
      <button data-act="deny" data-code="${esc(p.user_code)}">Deny</button>
      <button class="primary" data-act="approve" data-code="${esc(p.user_code)}">Approve</button></div></div>`;
}

// Try it: ask the model in use one question.

// Try It asks the smallest installed model, so the answer comes quickly.
function quickest() {
  const list = installed().filter((m) => m.size_bytes > 0);
  return list.length ? list.reduce((a, b) => (b.size_bytes < a.size_bytes ? b : a)) : inUse();
}

function viewTry() {
  const m = quickest();
  const ready = S?.gateway_up && S.status?.ollama?.ok && m;
  const answer = ui.asking ? `<span class="spinner"></span>Thinking… the first answer can take a while.`
    : ui.tryError ? `<span class="warn">${esc(ui.tryError)}</span>`
    : ui.answer ? esc(ui.answer.reply) : `<span class="muted">The answer appears here.</span>`;
  return `<div class="window"><div class="scroll">
    ${hero("Try It", ready ? `Ask ${m.name} anything. It's your smallest model, so it answers quickly, on ${here()}, and nothing you type leaves it.`
      : "Set up a model first: tray menu › Settings › Models.", false)}
    <div class="group"><div class="row"><textarea id="prompt" rows="3" placeholder="What's the capital of Portugal?" ${ready ? "" : "disabled"}>${esc(ui.prompt)}</textarea></div></div>
    <div class="inline" style="justify-content:flex-end;margin-top:10px">
      <button class="primary" data-act="ask" ${ready && !ui.asking ? "" : "disabled"}>Ask</button></div>
    <div class="group-title">Answer</div>
    <div class="group"><div class="row answer selectable">${answer}</div></div>
    ${ui.answer ? `<p class="note">Answered by ${esc(ui.answer.model)} on ${esc(here())}.</p>` : ""}
  </div></div>`;
}

// ---- rendering and events ----------------------------------------------

function render() {
  const views = { setup: viewSetup, settings: viewSettings, approve: viewApprove, try: viewTry };
  document.getElementById("app").innerHTML = (views[VIEW] || viewSettings)();
}

async function refresh(force) {
  try { S = await call("state"); } catch { S = null; }
  trackPool();
  const json = JSON.stringify(S);
  // Don't redraw under someone's typing, or when nothing changed.
  const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName);
  if (force || (json !== lastJSON && !typing)) { lastJSON = json; render(); }
}

function readInputs() {
  const q = document.getElementById("query"); if (q) ui.query = q.value;
  const l = document.getElementById("link"); if (l) ui.link = l.value;
  const p = document.getElementById("prompt"); if (p) ui.prompt = p.value;
}

async function runSearch() {
  readInputs();
  ui.searching = true; ui.searchError = ""; render();
  try { ui.results = await call("search", ui.query, ui.use, ui.everyone); }
  catch { ui.searchError = "Couldn't reach Hugging Face. Check the connection, or paste a link."; }
  ui.searching = false; render();
}

const actions = {
  beginAdd() {
    ui.add = { step: "choosing", nearby: [], computer: null, code: "", seq: null, helloing: false, helloSeq: 0, choosing: null, error: "" };
    ui.error = ""; render();
    call("startNearby").then(pollNearby, () => {});
  },
  // Hello runs in the app's background; trackPool picks up the code.
  async choose(el) {
    const a = ui.add; if (!a || a.step !== "choosing" || a.helloing) return;
    a.error = ""; a.helloing = true; a.helloSeq = 0;
    a.choosing = { id: el.dataset.id, name: el.dataset.name };
    render();
    try {
      const seq = await call("hello", el.dataset.id);
      if (ui.add === a) a.helloSeq = seq;
    } catch (e) {
      if (ui.add !== a) return;
      a.helloing = false; a.choosing = null; a.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again.");
      render();
    }
  },
  async approveComputer() {
    const a = ui.add; if (!a || a.step !== "check") return;
    a.step = "approving"; a.error = ""; render();
    try { a.seq = await call("approvePool", a.computer.id); }
    catch (e) { a.step = "choosing"; a.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    render();
  },
  cancelAdd() {
    if (!ui.add) return;
    if (ui.add.helloing) call("cancelHello");
    if (ui.add.step === "approving") call("cancelApprove");
    call("stopNearby");
    ui.add = null; render();
  },
  resumeSharing: () => act(() => call("resumeSharing")),
  pauseSharing: () => act(() => call("pauseSharing")),
  removeComputer: (el) => act(() => call("removeComputer", el.dataset.id)),
  async beginJoin() {
    ui.joinError = ""; ui.joinSeenOpen = false; ui.joinFrom = ""; ui.error = "";
    try {
      await call("openJoin");
      await refresh(); // so an earlier "joined" doesn't flash up
      ui.join = true;
    } catch (e) { ui.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    render();
  },
  // Confirms the code that was on screen when the button was drawn.
  async confirmCode(el) {
    const code = el.dataset.code;
    if (!code) return;
    ui.joinError = "";
    try { await call("confirmJoin", code); } catch (e) { ui.joinError = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    await refresh(true);
  },
  async rejectCode() {
    ui.joinError = "";
    try { await call("rejectJoin"); } catch { /* the wait carries on */ }
    await refresh(true);
  },
  async beginPhone() {
    ui.phoneError = ""; ui.phoneSeenOpen = false; ui.copied = false; ui.error = "";
    try {
      await call("openPhonePairing");
      await refresh(); // so an earlier "connected" doesn't flash up
      ui.phoneAdd = true;
    } catch (e) { ui.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    await refresh(true);
  },
  // Allows the code that was on screen when the button was drawn.
  async allowPhone(el) {
    const code = el.dataset.code;
    if (!code) return;
    ui.phoneError = "";
    try { await call("allowPhone", code); } catch (e) { ui.phoneError = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    await refresh(true);
  },
  async rejectPhone() {
    ui.phoneError = "";
    try { await call("rejectPhone"); } catch { /* the window is already closed */ }
    await refresh(true);
  },
  // Copies the link without showing it.
  async copyPhoneLink() {
    const link = pool()?.phone_pairing?.url;
    if (!link) return;
    let done = false;
    try { await navigator.clipboard.writeText(link); done = true; } catch { /* try the older way */ }
    if (!done) {
      const t = document.createElement("textarea");
      t.value = link; t.setAttribute("readonly", ""); t.style.cssText = "position:fixed;left:-9999px;top:0";
      document.body.appendChild(t); t.select();
      try { done = document.execCommand("copy"); } catch { /* nothing more to try */ }
      t.remove();
    }
    ui.copied = done;
    render();
    if (done) setTimeout(() => { ui.copied = false; render(); }, 2000);
  },
  async endPhone() {
    ui.phoneAdd = false; ui.copied = false; render();
    try { await call("closePhonePairing"); } catch { /* already closed */ }
    await refresh(true);
  },
  askRemovePhone(el) { ui.phoneRemove = { id: el.dataset.id, name: el.dataset.name }; render(); },
  cancelRemovePhone() { ui.phoneRemove = null; render(); },
  async removePhone(el) {
    ui.phoneRemove = null;
    await act(() => call("removePhone", el.dataset.id));
  },
  async endJoin() {
    ui.join = false; ui.inviting = false; render();
    try { await call("closeJoin"); } catch { /* already closed */ }
    await refresh(true);
  },
  next() {
    if (ui.step === "welcome") {
      if (S.status?.ollama?.ok) ui.step = "model"; else { ui.neededOllama = true; ui.step = "ollama"; }
    } else if (ui.step === "ollama") ui.step = "model";
    else if (ui.step === "model") ui.step = "ready";
    render();
  },
  back() {
    ui.step = ui.step === "model" ? (ui.neededOllama ? "ollama" : "welcome") : ui.step === "ollama" ? "welcome" : "model";
    render();
  },
  getOllama: () => call("installEngine"),
  installEngine: () => act(() => call("installEngine")),
  downloadRec: () => act(() => call("startDownload", recommended().name, true)),
  finish: () => act(() => call("finishSetup"), () => call("closeWindow")),
  rerunSetup: () => call("openWindow", "setup"),
  cancelDownload: () => act(() => call("cancelDownload")),
  get: (el) => confirmWhere(el.dataset.name, () => act(() => call("startDownload", el.dataset.name, installed().length === 0))),
  checkBigger: () => act(() => call("checkBigger")),
  cancelBigger: () => act(() => call("cancelBigger")),
  useBigger: (el) => act(() => call("setDefault", el.dataset.name)),
  getBigger(el) {
    const m = (bigger()?.models || []).find((x) => x.name === el.dataset.name);
    if (m && confirm(`Download ${m.title}? Answers come at ${biggerWords(m)}. It takes ${sizeOf(m.size_bytes)} of storage.${m.license_url ? " Check its licence before commercial use." : ""}`)) act(() => call("downloadBigger", m.name));
  },
  deleteBigger(el) {
    if (confirm(`Remove ${el.dataset.title} from ${here()}? You can download it again later.`)) act(() => call("deleteBigger", el.dataset.name));
  },
  openLink: (el) => call("open", el.dataset.url),
  sheetUse() { const go = ui.sheet.go; ui.sheet = null; go(); },
  sheetCancel() { ui.sheet = null; render(); },
  deleteModel(el) {
    if (confirm(`Remove ${el.dataset.name} from ${here()}? Apps using it will need another model.`)) act(() => call("deleteModel", el.dataset.name));
  },
  revoke(el) {
    if (confirm(`Remove ${el.dataset.name}? It will need to ask again to use Trace Engine.`)) act(() => call("revoke", el.dataset.id));
  },
  approve: (el) => act(() => call("approve", el.dataset.code)),
  deny: (el) => act(() => call("deny", el.dataset.code)),
  search: runSearch,
  async addLink() {
    readInputs();
    const name = await call("linkName", ui.link);
    if (!name) { ui.error = "That isn't a model link or name Trace Engine recognises."; render(); return; }
    ui.link = "";
    act(() => call("startDownload", name, installed().length === 0));
  },
  async ask() {
    readInputs();
    if (!ui.prompt.trim()) return;
    ui.asking = true; ui.tryError = ""; ui.answer = null; render();
    try { ui.answer = await call("try", ui.prompt); }
    catch (e) { ui.tryError = String(e?.message || e || "The model couldn't answer."); }
    ui.asking = false; render();
  },
};

// What an edition's hooks are given (window.teExt).
const te = { ui, esc, call, act, pool, spin, render: () => render(), refresh: (force) => refresh(force) };
Object.assign(actions, hook("actions") || {});

document.addEventListener("click", (e) => {
  const tab = e.target.closest("[data-tab]");
  if (tab) { ui.tab = tab.dataset.tab; render(); return; }
  const use = e.target.closest("[data-use]");
  if (use) { ui.use = use.dataset.use; ui.query = ""; runSearch(); return; }
  const el = e.target.closest("button[data-act]");
  if (el && !el.disabled && actions[el.dataset.act]) actions[el.dataset.act](el);
});

document.addEventListener("change", (e) => {
  const a = e.target.dataset.act;
  if (a === "login") act(() => call("setOpenAtLogin", e.target.checked));
  if (a === "everyone") { ui.everyone = e.target.checked; runSearch(); }
  if (a === "rule") act(() => call("setRules", { [e.target.dataset.key]: e.target.checked }));
  if (a === "jobs") act(() => call("setJobs", e.target.checked));
  if (a === "appJobs") act(() => call("setAppJobs", e.target.dataset.id, e.target.checked));
  if (a === "rulePct") act(() => call("setRules", { max_memory_pct: Number(e.target.value) }));
  if (a === "setDefault") { const name = e.target.value; confirmWhere(name, () => act(() => call("setDefault", name))); }
});

document.addEventListener("toggle", (e) => {
  if (e.target.matches?.("details.advanced")) {
    ui.advancedOpen = e.target.open;
    if (ui.advancedOpen && !ui.results) runSearch();
  }
}, true);

document.addEventListener("keydown", (e) => {
  // Dialogs on the Computers tab. Enter never presses a button here, so the
  // code match is only ever confirmed by clicking Yes. Escape is No while
  // matching, otherwise Cancel.
  if (ui.phoneRemove) {
    if (e.key === "Enter") e.preventDefault();
    if (e.key === "Escape") actions.cancelRemovePhone();
    return;
  }
  if (ui.phoneAdd) {
    if (e.key === "Enter") e.preventDefault();
    if (e.key === "Escape") { if (phoneStep().step === "check") actions.rejectPhone(); else actions.endPhone(); }
    return;
  }
  if (ui.join || ui.add) {
    if (e.key === "Enter") { e.preventDefault(); return; }
    if (e.key === "Escape") {
      if (ui.join) { if (joinStep().step === "match") actions.rejectCode(); else actions.endJoin(); }
      else actions.cancelAdd();
    }
    return;
  }
  if (e.key === "Enter" && e.target.id === "query") runSearch();
  if (e.key === "Enter" && e.target.id === "link") actions.addLink();
  if (e.key === "Enter" && !e.shiftKey && e.target.id === "prompt") { e.preventDefault(); actions.ask(); }
  if (e.key === "Escape" && VIEW !== "setup") call("closeWindow");
});

refresh(true);
setInterval(refresh, 1000);
setInterval(pollNearby, 1000);
