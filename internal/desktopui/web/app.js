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
  tab: window.TE_TAB || "computers",
  use: "chat", query: "", everyone: false, results: null, searching: false, searchError: "",
  link: "", prompt: "", answer: null, asking: false, tryError: "",
  busy: false, error: "",
  // The Apps page: its list, the search over it, and the dialog that finds
  // an app for another computer.
  far: null, farShares: false, farSeen: -1, farSearch: "", find: null, farRest: false,
  // The sheet for a model that runs on your computers together.
  sheet: null,
  // The computers on this network, and the one being connected.
  around: { looked: false, computers: [], others: [] },
  add: null,           // { step: "asking" | "check" | "approving" | "connected" | "failed", computer, code, seq, helloSeq, error }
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
//   addButtons(te) HTML in place of the computers on this network
//   afterAdd(te)  HTML under them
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

// Setup: Welcome, the computers on this network, then AI models for those
// who want them (the engine only if needed, a model), Ready.

function setupSteps() {
  return ["welcome", "computers", ...(ui.neededOllama ? ["ollama"] : []), "model", "ready"];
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
    body = hero("Welcome to Trace Engine", "Put all your computers to work as one.") +
      `<div class="group">
        ${point(icons.computers, "Connect your computers", "Macs, Windows PCs and Linux machines, on your own network.")}
        ${point(icons.jobs, "Share the work", "A big job is split up, and each computer takes some of it.")}
        ${point(icons.apps, "Use it from your apps", "Apps you approve can run jobs and use private AI models.")}
        ${row(S.os === "windows" ? "This PC brings" : "This computer brings", sys ? `${esc(sys.chip || "Processor")} · ${sys.memory_gb} GB of memory` : "Checking…")}
      </div>`;
    primary = `<button class="primary" data-act="next">Continue</button>`;
  } else if (ui.step === "computers") {
    const members = pool()?.members || [];
    body = hero("Connect Your Computers", "Open Trace Engine on each one. They appear here when they're on the same network.", false) +
      (members.length ? `<div class="group-title">Working with ${esc(here())}</div><div class="group">${members.map((m) =>
        `<div class="row"><div class="grow">${esc(m.name)}</div><span class="badge good">Connected</span></div>`).join("")}</div>` : "") +
      networkSection() + (hook("rulesSetBy") ? "" : `<div class="group" style="margin-top:14px">${jobsSwitch(`Let them run jobs on ${esc(here())}`, "Each program runs sealed off: it can't see your files or the network.")}</div>`);
    primary = `<button class="primary" data-act="next">Continue</button>`;
  } else if (ui.step === "ollama") {
    body = hero("Use AI Models Too?", "Your computers can also run private AI for your apps. It needs a free AI engine, set up for you here.", false) +
      engineCard() + (S.engine?.active ? `<p class="note">You can continue: it carries on in the background.</p>` : "");
    primary = S.engine?.active || S.engine?.installed
      ? `<button class="primary" data-act="next">Continue</button>`
      : `<button data-act="skipAI">Not Now</button>`;
  } else if (ui.step === "model") {
    if (!rec) {
      body = hero("AI Models", `${here()[0].toUpperCase() + here().slice(1)} has ${memory()} GB of memory. Connect a computer with more, and apps here can use the models on it.`, false);
      primary = `<button class="primary" data-act="next">Continue</button>`;
    } else {
      const have = isInstalled(rec.name);
      const d = downloading();
      body = hero("Choose an AI Model",
        have ? `This one suits ${here()}, and it's already installed. Add others any time in Settings.` : `Optional. This one suits ${here()}, and you can add others any time in Settings.`, false) +
        `<div class="group"><div class="row"><div class="tile">AI</div><div class="grow">
          <div class="label">${esc(rec.tier)} · ${esc(rec.name)}<span class="badge good">Suits ${esc(here())}</span></div>
          <div class="sub">${esc(rec.note)}</div></div>
          <div class="value">${have ? "Installed" : "About " + gb(rec.size_gb)}</div></div></div>` + downloadCard();
      const queued = S.download?.queued;
      primary = have || d || queued
        ? `<button class="primary" data-act="next">Continue</button>`
        : `<button data-act="skipAI">Not Now</button><button class="primary" data-act="downloadRec" ${ui.busy ? "disabled" : ""}>Download · ${gb(rec.size_gb)}</button>`;
    }
  } else {
    const d = downloading();
    body = hero("You're All Set", d ? `Your model is still downloading. You can close this; the tray menu shows its progress.`
      : `Trace Engine is running in the ${trayWord()}.`) +
      `<div class="group">
        ${d ? row("Still downloading", esc(d.model)) : ""}
        ${row("Find it in the tray", "The Trace loop icon")}
        ${row("Connect more computers", "Settings › Computers")}
        ${row("See which computer did what", "Settings › Activity")}
        ${row("Connect an app", "Use its Connect Trace button")}
      </div>`;
    primary = `<button class="primary" data-act="finish">Done</button>`;
  }
  const steps = setupSteps();
  return `<div class="window"><div class="scroll">${body}${errorLine()}</div>
    <div class="footer"><span class="step">Step ${steps.indexOf(ui.step) + 1} of ${steps.length}</span>
    ${back ? `<button data-act="back">Back</button>` : ""}${primary}</div>${ui.step === "computers" ? computerDialogs() : ""}</div>`;
}

// Settings: the computers first, then what they do (jobs, AI models), who
// may ask, and the rest.

function viewSettings() {
  const tabs = [["computers", "Computers"], ["run", "Apps"], ["jobs", "Activity"], ["models", "AI Models"], ["apps", "Connected"], ["general", "General"]];
  let body = "";
  if (!S || !S.gateway_up) body = `<p class="note">Trace Engine isn't running. Start it from the tray menu.</p>`;
  else if (ui.tab === "general") body = tabGeneral();
  else if (ui.tab === "models") body = tabModels();
  else if (ui.tab === "computers") body = tabComputers();
  else if (ui.tab === "jobs") body = tabJobs();
  else if (ui.tab === "run") body = tabRun();
  else body = tabApps();
  return `<div class="window"><div class="tabs">${tabs.map(([k, t]) =>
    `<button data-tab="${k}" class="${ui.tab === k ? "on" : ""}">${t}${k === "apps" && S?.pending?.length ? ` (${S.pending.length})` : ""}</button>`).join("")}</div>
    <div class="scroll">${body}${errorLine()}</div>${ui.tab === "computers" ? computerDialogs() : ""}${ui.tab === "models" && ui.sheet ? togetherSheet() : ""}${ui.tab === "run" && ui.find ? findDialog() : ""}${ui.tab === "apps" && ui.newApp ? newAppDialog() : ""}</div>`;
}

function tabGeneral() {
  const sys = S.system?.system;
  return `<div class="group-title">Startup</div><div class="group">
      <div class="row"><div class="grow"><div class="label">Open at login</div>
        <div class="sub">Apps you connect only work while Trace Engine runs.</div></div>
        <label class="switch"><input type="checkbox" data-act="login" ${S.open_at_login ? "checked" : ""}><span></span></label></div>
    </div>
    <div class="group-title">About</div><div class="group">
      ${sys ? row(S.os === "windows" ? "This PC" : "This computer", `${esc(sys.chip || "Processor")} · ${sys.memory_gb} GB memory`) : ""}
      ${row("Version", esc(S.version))}
    </div>
    <div class="group-title">Setup</div><div class="group"><div class="row"><div class="grow">
      <div class="label">Run setup again</div><div class="sub">Walks through the first-run steps again. Nothing is removed.</div></div>
      <button data-act="rerunSetup">Run Setup…</button></div></div>`;
}

// The AI models the other computers have and this one doesn't.
function modelsElsewhere() {
  return (pool()?.members || []).filter((m) => m.status && !m.status.away).map((m) => ({ name: m.name, st: m.status,
    models: (m.status.models || []).filter((x) => !isInstalled(x)).sort() })).filter((c) => c.models.length);
}
const waitingWords = {
  in_use: "Someone is using it, so it helps once they stop. To let it help any time, turn off \u201cOnly when I'm not using it\u201d there, in Settings \u203a Computers.",
  on_battery: "It helps once it's plugged in.", paused: "Sharing is paused on it.",
  off: "To use this, turn on sharing there, in Settings \u203a Computers.",
};
function elsewhereSection() {
  const rows = modelsElsewhere().flatMap((c) => c.models.map((m) => {
    const using = m === S.status?.chosen_model;
    const wait = Object.hasOwn(waitingWords, c.st.why) ? waitingWords[c.st.why] : c.st.sharing === false ? "It isn't sharing right now." : "";
    return `<div class="row"><div class="grow"><div class="label">${esc(m)}${using ? ` <span class="badge good">In use</span>` : ""}</div>
      <div class="sub">On ${esc(c.name)}</div>${wait ? `<div class="sub">${esc(wait)}</div>` : ""}</div>
      ${using ? "" : `<button data-act="useElsewhere" data-name="${esc(m)}">Use</button>`}</div>`;
  }));
  return rows.length ? `<div class="group-title">On your other computers</div><div class="group">${rows.join("")}</div>` : "";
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

// What one app asked lately, under its answers on the Activity page. The
// words come from apps, so they are escaped.
function askedBy(app) {
  const all = (S.requests || []).filter((q) => q.app === app), shown = all.filter((q) => !q.hidden).slice(0, 10);
  if (!shown.length) return `<div class="sub">${all.length ? "What phones ask isn't shown." : "Nothing asked since Trace Engine opened."}</div>`;
  const time = (at) => new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return shown.map((q) => `<div class="asked"><span>${esc(time(q.at))}</span><p>${esc(q.question || "A picture or file")}</p><span>${q.by === "This computer" ? "This computer" : esc(q.by)}</span></div>`).join("");
}

const tokens = (n) => Number(n).toLocaleString("en-GB") + " tokens";

// How much a model can take in at once: Automatic, or the person's choice.
function roomSelect(m) {
  const r = m.room;
  if (!r) return "";
  if (!r.options?.length) return `<div class="sub">Room: ${tokens(r.tokens)} while your computers share it</div>`;
  return `<div class="sub room">Room: <select data-act="setRoom" data-name="${esc(m.name)}" aria-label="Room for ${esc(m.name)}" title="How much it can take in at once">
    <option value="0" ${r.chosen ? "" : "selected"}>Automatic (${tokens(r.chosen ? r.automatic : r.tokens)})</option>${(r.options || []).map((o) =>
    `<option value="${Number(o.tokens)}" ${o.tokens === r.chosen ? "selected" : ""}>${tokens(o.tokens)}${o.fits ? "" : " · may not fit"}</option>`).join("")}</select></div>`;
}

function tabModels() {
  if (!S.status?.ollama?.ok) {
    return elsewhereSection() + `<div class="group-title">AI engine</div>` + engineCard() + biggerSection();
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
          `<option value="${esc(m.name)}" ${!bigger()?.in_use && m.name === cur?.name ? "selected" : ""}>${esc(tierLabel(m.name))}</option>`).join("")}${modelsElsewhere().flatMap((c) => c.models.map((m) =>
          `<option value="${esc(m)}" ${m === S.status?.chosen_model ? "selected" : ""}>${esc(m)} · on ${esc(c.name)}</option>`)).join("")}</select>
      </div></div></div>
      <p class="note">${esc([bigger()?.in_use ? "" : note, "Apps get this one unless they ask for another."].filter(Boolean).join(" "))}</p>
      <div class="group-title">On ${esc(here())}</div><div class="group">${ms.map((m) =>
        `<div class="row"><div class="grow">${esc(m.name)}${whereLine(m.name) ? `<div class="sub">${whereLine(m.name)}</div>` : ""}${roomSelect(m)}</div><div class="value">${sizeOf(m.size_bytes)}</div>
          <button class="icon danger" title="Remove" data-act="deleteModel" data-name="${esc(m.name)}">Remove</button></div>`).join("")}</div>
      ${ms.some((m) => m.room) ? `<p class="note">Room is how much a model can take in at once: long messages, files and an app's instructions. More room uses more memory. A thousand tokens is about 750 words.</p>` : ""}`;
  }
  out += elsewhereSection();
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
      <p class="note">Searching sends only your search words to Hugging Face. Your prompts are never part of it.</p>
    </div></details>`;
  return out;
}

// Apps: every app on the person's computers, and which computer runs each.
// Names come from other computers and from the store, so all are escaped.

async function pollFar() {
  if (VIEW !== "settings" || ui.tab !== "run" || !S?.gateway_up) return;
  if (ui.farSeen < 0) { ui.farSeen = 0; call("lookForApps"); }
  const f = await call("farApps", ui.farSeen);
  if (!f || f.same || !f.view) return;
  if (document.activeElement?.tagName === "SELECT") return; // its list may be open
  ui.far = f.view; ui.farSeen = f.view.seq; ui.farShares = f.shares;
  if (ui.find) return runFind();
  render();
}

const farTile = (r) => (r.icon ? `<img class="appicon" src="${esc(r.icon)}" alt="">` : `<div class="tile">${esc((r.name || "?")[0].toUpperCase())}</div>`);
const adders = () => (ui.far?.computers || []).filter((c) => c.can_add);

function farRow(r) {
  const many = r.places.length > 1;
  const where = r.adding ? `<span class="spinner"></span>`
    : many ? `<select data-act="chooseApp" data-key="${esc(r.key)}" aria-label="Where ${esc(r.name)} runs">${r.places.map((p) =>
      `<option value="${esc(p.id)}" ${p.id === r.at ? "selected" : ""}>${esc(p.computer)}</option>`).join("")}</select>`
    : r.here && !r.moved && adders().length ? `<button data-act="findFor" data-key="${esc(r.key)}" data-name="${esc(r.name)}">Find…</button>`
    : `<span class="value">${esc(r.at_name)}</span>`;
  const sub = r.adding ? `Being added to ${esc(r.adding)}. This can take a few minutes.` : "";
  return `<div class="row">${farTile(r)}<div class="grow"><div class="label">${esc(r.name)}</div>${sub ? `<div class="sub">${sub}</div>` : ""}</div>
    ${where}<button data-act="openFar" data-key="${esc(r.key)}">Open</button></div>
    ${r.bring && !r.adding ? `<div class="row under"><div class="grow"><div class="label">Bring your logins</div><div class="sub">Sign-ins, saved passwords, bookmarks and history from ${esc(here())}.</div></div>
      <button data-act="bringLogins" data-key="${esc(r.key)}" data-name="${esc(r.name)}" data-to="${esc(r.at_name)}">Bring…</button></div>` : ""}`;
}

function tabRun() {
  const f = ui.far;
  if (!f) return `<p class="note"><span class="spinner"></span>Looking for your apps…</p>`;
  const q = ui.farSearch.trim().toLowerCase();
  const rows = f.rows.filter((r) => !q || r.name.toLowerCase().includes(q));
  const moved = rows.filter((r) => r.moved), far = rows.filter((r) => !r.moved && !r.here);
  const can = rows.filter((r) => !r.moved && r.here && r.places.length > 1), rest = rows.filter((r) => !r.moved && r.here && r.places.length < 2);
  const part = (title, list, note) => (list.length ? `<div class="group-title">${title}</div><div class="group">${list.map(farRow).join("")}</div>${note ? `<p class="note">${note}</p>` : ""}` : "");
  const usual = S.os === "windows" ? "They're in your Start menu too, with the other computer's name." : "Open these as you always do. If the other computer is off, the one here opens.";
  let out = `<div class="inline" style="margin-top:14px"><input type="text" id="farSearch" placeholder="Search your apps" value="${esc(ui.farSearch)}">
    ${adders().length ? `<button data-act="findFor" data-key="" data-name="">Add App…</button>` : ""}</div>
    <p class="note">Choose where each app runs. One that runs on another computer opens in a window here and uses that computer's memory and processor.</p>
    ${f.problem ? `<p class="note warn">${esc(f.problem)}</p>` : ""}${f.note ? `<p class="note">${esc(f.note)}</p>` : ""}`;
  if (!f.computers.length && !f.looking) out += `<div class="group" style="margin-top:12px"><div class="row"><div class="grow"><div class="label">Connect another computer first</div>
    <div class="sub">Then its apps are here, and yours can run on it.</div></div><button class="primary" data-tab="computers">Connect…</button></div></div>`;
  out += part(`Moved off ${esc(here())}`, moved, usual);
  out += part("Can move", can, `An app starts fresh on the other computer, so sign in to it there once. The one here stays.`);
  out += part("On your other computers", far);
  const quiet = f.computers.filter((c) => c.why);
  if (quiet.length) out += `<div class="group" style="margin-top:12px">${quiet.map((c) => row(esc(c.name), "", esc(c.why))).join("")}</div>`;
  if (f.looking && !can.length && !far.length) out += `<p class="note"><span class="spinner"></span>Asking your other computers…</p>`;
  if (S.os === "linux") out += `<div class="group-title">Sharing</div><div class="group"><div class="row"><div class="grow"><div class="label">Let my other computers use this one's apps</div>
    <div class="sub">They can open any app here and use it as you would. For computers you own.</div></div>
    <label class="switch"><input type="checkbox" data-act="shareApps" ${ui.farShares ? "checked" : ""}><span></span></label></div></div>`;
  if (rest.length) out += `<details class="advanced" data-act="farRest" ${ui.farRest || q ? "open" : ""}><summary>${rest.length} more on ${esc(here())}</summary>
    <div class="group">${rest.map(farRow).join("")}</div></details>`;
  return out;
}

// Finds an app for another computer in everything it can add.
function findDialog() {
  const d = ui.find, cs = adders(), c = cs.find((x) => x.id === d.on) || cs[0];
  if (!c) return "";
  const typed = d.typed.trim();
  const link = /^https:\/\/\S+\.appimage$/i.test(typed), site = !link && /^(https:\/\/)?[^\s/]+\.[a-z]{2,}(\/\S*)?$/i.test(typed);
  const item = (id, name, about, extra) => `<div class="row"><div class="grow"><div class="label">${esc(name)}</div><div class="sub">${esc(about || "")}</div>${extra || ""}</div>
    <button data-act="getApp" data-on="${esc(c.id)}" data-app="${esc(id)}" data-name="${esc(d.name || name)}">${d.key ? "Use This" : "Add"}</button></div>`;
  let list = "";
  if (link) list += item(typed, d.name || typed.split("/").pop().replace(/[^A-Za-z].*$/, ""), `This download, from ${typed.split("/")[2]}. Add it only if you trust the site.`);
  if (site) { const u = typed.startsWith("https://") ? typed : "https://" + typed; list += item("web:" + u, d.name || u.split("/")[2].replace(/^www\./, ""), "This website, in its own window"); }
  list += d.found.map((s) => item(s.id, s.name, s.about, s.maker ? `<div class="sub good">✓ From ${esc(s.maker)}, checked by Flathub</div>` : `<div class="sub">Maker not checked by Flathub</div>`)).join("");
  if (!list) list = `<div class="row muted">${!c.store ? `Getting the list of apps from ${esc(c.name)}…` : typed ? `No app by that name for ${esc(c.name)}. Paste the link to its Linux download (.AppImage), or its website.` : "Type an app's name."}</div>`;
  return `<div class="overlay"><div class="dialog find"><h2>${d.name ? `Find ${esc(d.name)} for another computer` : "Add an app to another computer"}</h2>
    <div class="inline"><input type="text" id="findText" placeholder="App name, website or download link" value="${esc(d.typed)}">
    ${cs.length > 1 ? `<select data-act="findOn">${cs.map((x) => `<option value="${esc(x.id)}" ${x.id === c.id ? "selected" : ""}>${esc(x.name)}</option>`).join("")}</select>` : ""}</div>
    <div class="group found">${list}</div>
    <div class="actions"><span class="note" style="flex:1">${c.store ? `${c.store.toLocaleString()} apps for ${esc(c.name)}, from Flathub` : ""}</span><button data-act="findCancel">Cancel</button></div></div></div>`;
}

async function runFind() {
  const d = ui.find; if (!d) return;
  const c = adders().find((x) => x.id === d.on) || adders()[0];
  const typed = d.typed, found = c ? await call("findApps", typed, c.id) : [];
  if (ui.find !== d || d.typed !== typed) return; // more was typed
  d.found = found || []; render();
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
    <p class="note">Removing an app cuts it off at once. It can ask to connect again.</p>
    <div class="group" style="margin-top:14px"><div class="row"><div class="grow"><div class="label">Connect another app</div>
      <div class="sub">For an app that asks for an address and a key.</div></div>
      <button data-act="newApp">Connect…</button></div></div>`;
  return out;
}

// Connects an app with no Connect Trace button: the person names it, then
// copies the address and key into it. The key is shown this once.
function newAppDialog() {
  const d = ui.newApp;
  if (!d.key) return `<div class="overlay"><div class="dialog"><h2>Connect Another App</h2>
    <p style="margin:0">Give it the app's name, so you know which one it is.</p>
    <input type="text" id="newAppName" maxlength="64" placeholder="App name, for example DeepChat" value="${esc(d.name)}">
    ${d.error ? `<p class="note warn" style="margin:0">${esc(d.error)}</p>` : ""}
    <div class="actions"><button data-act="newAppDone" ${d.busy ? "disabled" : ""}>Cancel</button><button class="primary" data-act="newAppMake" ${d.busy ? "disabled" : ""}>Continue</button></div></div></div>`;
  const field = (what, label, value) => `<div><div class="label">${label}</div><div class="inline"><input type="text" readonly aria-label="${label}" value="${esc(value)}">
    <button data-act="newAppCopy" data-what="${what}">${d.copied === what ? "Copied" : "Copy"}</button></div></div>`;
  return `<div class="overlay"><div class="dialog"><h2>Paste These Into ${esc(d.app_name)}</h2>
    ${field("address", "Address", d.address + "/v1")}
    ${field("key", "Key", d.key)}
    <p class="note" style="margin:0">Choose “OpenAI compatible” in the app. If it adds /v1 to the address itself, leave that part off. The key is shown only now.</p>
    <div class="actions"><button class="primary" data-act="newAppDone">Done</button></div></div></div>`;
}


// Computers: this computer, the ones working with it, and the two ways to
// pair. Names come from other computers on the network, so every one is
// escaped.

const pool = () => S?.pool || null;

// Why a computer isn't taking work, by the codes the gateway sends. A code
// not listed here shows nothing.
const memberWhy = { in_use: "In use", on_battery: "On battery", paused: "Paused", off: "Sharing off", rules_not_read: "Starting" };

function memberState(st) {
  if (st.away) return st.waking === "waking" ? "Waking up…" : st.waking === "failed" ? "Didn't wake" : "Away";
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
  rows.push(row("Stay awake for your other computers", `While it's ${p.laptop ? "plugged in and " : ""}sharing. The screen can still turn off.${p.laptop ? " Keep the lid open." : ""}`, sw("stay_awake", r.stay_awake !== false)));
  rows.push(row("Wake your other computers when you need them", "When you use a model, app or folder on one that is asleep.", sw("auto_wake", r.auto_wake !== false)));
  rows.push(row("Run big AI models together", "For models too big for one computer. Turn it on for each computer that takes part, and only with computers you trust.", sw("combine", r.combine)));
  rows.push(`<div class="row"><div class="grow"><div class="label">Use at most</div></div>
    <select data-act="rulePct"${off}>${[25, 50, 75, 90].map((n) => `<option value="${n}" ${r.max_memory_pct === n ? "selected" : ""}>${n}% of memory</option>`).join("")}</select></div>`);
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

const svg = (d) => `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
const icons = {
  computers: svg(`<rect x="2" y="4" width="13" height="9" rx="1.5"/><path d="M8 13v3M5 16h5"/><rect x="13" y="11" width="8" height="6" rx="1"/><path d="M12 20h10"/>`),
  jobs: svg(`<path d="M12 3 3 8l9 5 9-5-9-5zM3 12l9 5 9-5M3 16l9 5 9-5"/>`),
  apps: svg(`<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="18" r="2.5"/><path d="M6 8.5C6 14 18 10 18 15.5"/>`),
  laptop: svg(`<rect x="5" y="5" width="14" height="10" rx="1.5"/><path d="M2.5 19h19"/>`),
};
const point = (icon, title, sub) => `<div class="row"><span class="mark">${icon}</span><div class="grow"><div class="label">${title}</div><div class="sub">${sub}</div></div></div>`;
const iconFor = (name) => /book|laptop/i.test(String(name || "")) ? icons.laptop : computerIcon;

function jobsSwitch(title, sub) {
  return `<div class="row"><div class="grow"><div class="label">${title}</div><div class="sub">${sub}</div></div>
    <label class="switch"><input type="checkbox" data-act="jobs" ${pool()?.jobs ? "checked" : ""} ${hook("rulesSetBy") ? "disabled" : ""}><span></span></label></div>`;
}

// The picture of someone's computers: what they add up to, and each one
// joined to this one, lit up while it works.
function computerMap(removable) {
  const p = pool();
  if (!p?.self) return "";
  const num = (v) => Number(v) || 0, space = (gb) => gb < 1000 ? `${Math.round(gb)} GB` : `${(gb / 1000).toFixed(gb < 10000 ? 1 : 0)} TB`;
  const pieces = {};
  for (const j of S.jobs || []) if (j.state === "running") for (const w of j.where || []) pieces[w.id] = (pieces[w.id] || 0) + num(w.running);
  const others = (p.members || []).map((m) => ({ id: m.id, name: m.name, s: m.status || {}, here: !!m.status && !m.status.away,
    state: m.status ? memberState(m.status) : "Connecting" }));
  const all = [{ id: "", name: "This computer", kind: p.self.name, s: p.self, here: true, state: "Ready" }, ...others];
  const here = all.filter((m) => m.here), sum = (k) => here.reduce((n, m) => n + num(m.s[k]), 0);
  const stat = (value, label) => `<div class="stat"><b>${value}</b><span>${label}</span></div>`;
  // The model they run together, and the part each holds.
  const split = p.split && Array.isArray(p.split.parts) && p.split.parts.length ? p.split : null;
  const size = (gb) => gb < 9.95 ? `${gb.toFixed(1)} GB` : `${Math.round(gb)} GB`;
  const whole = split ? split.parts.reduce((n, q) => n + num(q.gb), 0) : 0;
  const splitBar = split ? `<div class="split${split.ready ? "" : " loading"}"><div class="split-top"><b>${esc(split.model)}</b><span>${whole ? `${size(whole)}, split` : "Split"} between ${split.parts.length} computers</span></div>
    <div class="shares">${split.parts.map((q, i) => `<i class="c${i % 6}" style="width:${whole ? 100 * num(q.gb) / whole : 100 / split.parts.length}%"></i>`).join("")}</div></div>` : "";
  const tile = (m) => {
    const part = split && m.here ? split.parts.findIndex((q) => q.id === m.id) : -1;
    const holds = part < 0 ? "" : !split.ready ? "Loading its part" : num(split.parts[part].gb) ? `Holds ${size(num(split.parts[part].gb))}` : split.busy ? "Answering" : "Holds a part";
    const n = m.here ? num(pieces[m.id]) : 0, busy = n > 0 || (part >= 0 && split.busy) || (m.id !== "" && m.here && num(m.s.busy) > 0);
    const card = String(m.s.graphics || "").replace(/Apple |NVIDIA |GeForce |AMD |Radeon |Intel /g, "");
    const gpu = num(m.s.gpu_cores) ? `${esc(card)} · ${num(m.s.gpu_cores)}-core GPU` : num(m.s.graphics_gb) ? `${esc(card)} · ${num(m.s.graphics_gb)} GB` : esc(card);
    return `<div class="machine${busy ? " busy" : ""}${m.here ? "" : " away"}${part < 0 ? "" : ` part p${part % 6}`}"><div class="top">${iconFor(m.kind || m.name)}<b>${esc(m.name)}</b>
        ${m.id && removable ? `<button class="x" data-act="removeComputer" data-id="${esc(m.id)}" aria-label="Remove ${esc(m.name)}" title="Remove">×</button>` : ""}</div>
      <span>${[num(m.s.cores) ? `${num(m.s.cores)} cores` : "", num(m.s.memory_gb) >= 1 ? `${Math.round(num(m.s.memory_gb))} GB` : ""].filter(Boolean).join(" · ")}</span>
      <span title="${esc(m.s.graphics || "")}">${gpu}</span>
      ${num(m.s.free_disk_gb) >= 1 ? `<span>${space(num(m.s.free_disk_gb))} free</span>` : ""}
      <span class="state">${n ? `Running ${n} ${n === 1 ? "piece" : "pieces"}` : holds ? `<i class="dot c${part % 6}"></i>${holds}` : busy ? "Answering" : m.state}${m.s.away && m.s.can_wake && m.s.waking !== "waking" ? ` <button class="link" data-act="wakeComputer" data-id="${esc(m.id)}">${m.s.waking === "failed" ? "Try again" : "Wake"}</button>` : ""}</span></div>`;
  };
  const stuck = others.filter((m) => m.s.away && m.s.waking === "failed").map((m) => esc(m.name));
  const wakeNote = stuck.length ? `<p class="note">Press a key on ${stuck.join(" and ")} to wake it. To wake a computer from here, it has to allow that: on a Mac, "Wake for network access" in System Settings; on Windows, "Allow this device to wake the computer" for its network adapter in Device Manager. A cable works best.</p>` : "";
  const versions = others.filter((m) => m.here && (m.s.version === "older" || m.s.version === "newer")).map((m) => `<p class="note">${m.s.version === "older"
    ? `${esc(m.name)} has an older Trace Engine. What both versions can do still works. Update it there for the rest.`
    : `${esc(m.name)} has a newer Trace Engine. What both versions can do still works. Update this computer for the rest.`}</p>`).join("");
  const title = all.length === 1 ? "This computer" : here.length === all.length ? `${all.length} computers, working as one` : `${here.length} of ${all.length} computers here now`;
  return `<div class="group together"><div class="label">${title}</div>
    <div class="stats">${stat(sum("cores"), "processor cores")}${sum("gpu_cores") ? stat(sum("gpu_cores"), "graphics cores") : ""}${stat(Math.round(sum("memory_gb")) + " GB", "memory")}${sum("graphics_gb") ? stat(sum("graphics_gb") + " GB", "on graphics cards") : ""}${sum("free_disk_gb") >= 1 ? stat(space(sum("free_disk_gb")), "storage free") : ""}</div>
    ${splitBar}<div class="map">${tile(all[0])}<div class="stem"></div><div class="branches">${others.length ? others.map(tile).join("")
      : `<div class="machine empty"><b>+</b><span>Connect another<br>and it adds up here</span></div>`}</div></div></div>${wakeNote}${versions}`;
}

// Which computers did a job, as one bar in their colours with a key.
function jobPlaces(j) {
  const w = j.where || [], c = (i) => `c${i % 6}`;
  return `<div class="shares">${w.map((p, i) => `<i class="${c(i)}" style="width:${100 * (Number(p.done) || 0) / Math.max(1, j.pieces)}%"></i>`).join("")}</div>
    <div class="key">${w.map((p, i) => `<span><i class="${c(i)}"></i>${p.id ? esc(p.name) : "This computer"} ${Number(p.done) || 0}</span>`).join("")}</div>`;
}

// Every computer on this network, ready to connect with one click. Names
// come from other computers, so they are escaped.
function networkSection() {
  const own = hook("addButtons");
  if (typeof own === "string") return own;
  const mine = new Set((pool()?.members || []).map((m) => m.id));
  const ready = ui.around.computers.filter((c) => !mine.has(c.id));
  const rows = ready.map((c) => `<div class="row"><div class="tile">${iconFor(c.name)}</div><div class="grow"><div class="label">${esc(c.name)}</div>
      <div class="sub">Ready to connect</div></div><button class="primary" data-act="connect" data-id="${esc(c.id)}" data-name="${esc(c.name)}">Connect</button></div>`)
    .concat(ui.around.others.map((c) => `<div class="row faint"><div class="tile">${iconFor(c.name)}</div><div class="grow"><div class="label">${esc(c.name)}</div>
      <div class="sub">Open Trace Engine on it to connect</div></div></div>`));
  if (!ready.length) rows.push(`<div class="row muted"><span class="spinner"></span><div class="grow">${ui.around.looked
    ? "Open Trace Engine on another computer on this network and it appears here." : "Looking around your network…"}</div></div>`);
  const findable = !!pool()?.findable;
  rows.push(`<div class="row"><div class="grow"><div class="label">Let other computers find this one</div>
    <div class="sub">They see its name while Trace Engine is open. Connecting always asks you first.</div></div>
    <label class="switch"><input type="checkbox" data-act="findable" ${findable ? "checked" : ""}><span></span></label></div>`);
  // The older way: this computer waits by itself for a while.
  if (!findable || typeof X.joinWait === "function") rows.push(`<div class="row"><button data-act="beginJoin">Wait to Be Connected…</button></div>`);
  return `<div class="group-title">On your network</div><div class="group">${rows.join("")}</div>${hook("afterAdd") || ""}`;
}

// Jobs given to this computer, and whether it runs them for the others.
function jobDetail(j) {
  const parts = [];
  if (j.state === "done") parts.push(j.pieces === 1 ? "Done" : `Done, all ${j.pieces}`);
  else if (j.state === "failed") parts.push(j.pieces === 1 ? "Didn't finish" : `${j.done} of ${j.pieces} finished, ${j.failed} didn't`);
  else if (j.state === "stopped") parts.push(j.pieces ? `Stopped after ${j.done} of ${j.pieces}` : "Stopped");
  else {
    parts.push(j.pieces <= 1 ? "Running" : `${j.done} of ${j.pieces}`);
    if (typeof j.seconds_left === "number") parts.push(j.seconds_left < 60 ? "under a minute left" : `about ${Math.round(j.seconds_left / 60)} min left`);
  }
  if (j.computers?.length) parts.push("on " + j.computers.join(", "));
  return esc(parts.join(" · "));
}

const STRETCHES = [["today", "Today"], ["week", "7 Days"], ["month", "30 Days"], ["all", "All Time"]];

// Bars for the hours, days or months of the stretch.
function activityBars(a) {
  const n = (b) => (Number(b.answers) || 0) + (Number(b.jobs) || 0);
  const bars = a.bars || [], most = Math.max(1, ...bars.map(n));
  const when = (at) => { const d = new Date(at);
    return a.range === "today" ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
      : bars.length > 1 && new Date(bars[1].at) - new Date(bars[0].at) > 26 * 864e5 ? d.toLocaleDateString([], { month: "short", year: "numeric" })
      : d.toLocaleDateString([], { day: "numeric", month: "short" }); };
  if (!bars.length) return "";
  return `<div class="bars">${bars.map((b) => `<i title="${esc(when(b.at))}: ${Number(b.answers) || 0} answers, ${Number(b.jobs) || 0} jobs" style="height:${n(b) ? Math.max(6, 100 * n(b) / most) : 0}%"></i>`).join("")}</div>
    <div class="barends"><span>${esc(when(bars[0].at))}</span><span>${a.range === "today" ? "Now" : esc(when(bars[bars.length - 1].at))}</span></div>`;
}

const many = (n, one) => `${Number(n || 0).toLocaleString()} ${one}${Number(n) === 1 ? "" : "s"}`;

function tabJobs() {
  const a = S.activity || {}, jobs = a.jobs || [], answers = a.answers || [], apps = a.apps || [];
  const total = (x) => (x.where || []).reduce((n, w) => n + (Number(w.done) || 0), 0);
  const day = (at) => new Date(at).toLocaleString([], a.range === "today" ? { hour: "2-digit", minute: "2-digit" } : { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const chosen = ui.activityApp || "", names = chosen && !apps.includes(chosen) ? [chosen, ...apps] : apps;
  const top = `<div class="inline" style="margin-bottom:12px"><div class="segmented" style="flex:1">${STRETCHES.map(([k, t]) =>
      `<button data-act="stretch" data-range="${k}" class="${(ui.stretch || "today") === k ? "on" : ""}">${t}</button>`).join("")}</div>
    ${names.length > 1 || chosen ? `<select data-act="activityApp"><option value="">All apps</option>${names.map((n) => `<option value="${esc(n)}" ${n === chosen ? "selected" : ""}>${esc(n)}</option>`).join("")}</select>` : ""}</div>`;
  const nothing = !jobs.length && !answers.length;
  return top + (nothing ? `<div class="group"><div class="row muted">Nothing ${(ui.stretch || "today") === "today" ? "yet today" : "here yet"}. Use a connected app as you normally would, and you'll see here which of your computers did the work.</div></div>`
    : `<div class="group"><div class="row"><div class="grow"><div class="label">${[a.total ? many(a.total, "answer") : "", a.job_count ? many(a.job_count, "job") : ""].filter(Boolean).join(" · ")}</div>${activityBars(a)}</div></div></div>`) +
    (jobs.length ? `<div class="group-title">Shared jobs</div><div class="group">${jobs.slice(0, ui.allJobs ? 100 : 5).map((j) => `<div class="row"><div class="grow"><div class="label">${esc(j.name)}</div>
      <div class="sub">${[esc(j.app || ""), esc(day(j.created_at))].filter(Boolean).join(" · ")}</div>
      ${(j.where || []).length ? jobPlaces(j) : j.state === "running" ? `<div class="progress"><div style="width:${Math.max(2, j.pieces ? 100 * (j.done + j.failed) / j.pieces : 0)}%"></div></div>` : ""}
      <div class="sub">${jobDetail(j)}</div></div>${j.state === "running" ? `<button data-act="stopJob" data-id="${esc(j.id)}">Stop</button>` : ""}</div>`).join("")}</div>
      ${jobs.length > 5 ? `<div class="inline" style="margin-top:10px"><button data-act="allJobs">${ui.allJobs ? "Show Fewer" : `Show ${jobs.length < a.job_count ? "the Last" : "All"} ${jobs.length}`}</button></div>` : ""}` : "") +
    (answers.length ? `<div class="group-title">AI answers</div><div class="group">${answers.map((x) => `<div class="row"><div class="grow"><details data-act="askedBy" data-app="${esc(x.app)}" ${ui.askedBy === x.app ? "open" : ""}>
      <summary><span class="label">${esc(x.app)}</span><span class="muted">${many(total(x), "answer")}</span></summary>${askedBy(x.app)}</details>
      ${jobPlaces({ pieces: total(x), where: (x.where || []).map((w) => ({ id: w.name === "This computer" ? "" : w.name, name: w.name, done: w.done })) })}</div></div>`).join("")}</div>` : "") +
    `<div class="inline" style="margin-top:12px"><p class="note" style="flex:1;margin:0">Kept on ${esc(here())} until you clear it. The questions themselves are never saved.</p>${nothing ? "" : `<button data-act="clearActivity">Clear History…</button>`}</div>
    <div class="group-title">This computer</div><div class="group">${jobsSwitch("Run jobs for my other computers", "On once you connect a computer. Each job runs sealed off: it can't see files or the network.")}</div>`;
}

function tabComputers() {
  const members = pool()?.members || [];
  const removable = hook("removable") !== false;
  const last = pool()?.last_answer, fb = pool()?.fallback;
  const notes = !members.length ? "" : (last && last.by ? `<p class="note">Last answer: ${esc(last.by)}</p>` : "") +
    (fb && fb.asked && fb.using ? `<p class="note">${fallbackNote(fb)}</p>` : "");
  return `${hook("top") || ""}${computerMap(removable)}${notes}${networkSection()}${sharesSection()}${phonesSection()}`;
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

// Connecting to a computer on the network: ask it, compare the codes, done.
function addDialog() {
  const a = ui.add, name = esc(a.computer.name);
  let body = "", buttons = `<button data-act="cancelAdd">Cancel</button>`;
  if (a.step === "asking") {
    body = `<h2>Asking ${name}</h2>` + spin("A window is opening on it.");
  } else if (a.step === "check") {
    body = `<h2>Is ${name} showing this code?</h2>${codeBox(a.code)}<p style="margin:0">If it is, press Codes Match here and on ${name}.</p>`;
    buttons += `<button class="primary" data-act="approveComputer">Codes Match</button>`;
  } else if (a.step === "approving") {
    body = `<h2>Now press Codes Match on ${name}</h2>${codeBox(a.code)}${spin("It connects as soon as you do.")}`;
  } else if (a.step === "connected") {
    body = `<h2>Connected</h2><p style="margin:0"><span class="badge good">✓</span> ${name} and this computer now work together.</p>`;
    buttons = `<button class="primary" data-act="cancelAdd">Done</button>`;
  } else {
    body = `<h2>Not connected</h2><p style="margin:0">${esc(a.error)}</p>`;
    buttons += `<button class="primary" data-act="connect" data-id="${esc(a.computer.id)}" data-name="${name}">Try Again</button>`;
  }
  return `<div class="overlay"><div class="dialog">${body}<div class="actions">${buttons}</div></div></div>`;
}

// The window that opens by itself when another computer asks to connect.
function viewConnect() {
  const j = pool()?.join;
  const shell = (title, sub, body, buttons) => `<div class="window"><div class="scroll">${hero(title, sub, false)}${body}${errorLine()}</div>
    <div class="footer"><span class="step"></span>${buttons}</div></div>`;
  const from = ui.joinFrom || "Another computer";
  if (j?.asked && j.open && j.code) {
    if (j.confirmed) return shell(`Connecting to ${from}`, `Finish on ${from} if it's still asking.`, spin("One moment…"), "");
    return shell(`“${from}” wants to connect`, `Your computers will share their work. Only connect if ${from} shows this code too.`, codeBox(j.code),
      `<button data-act="refuseConnect">Don't Connect</button><button class="primary" data-act="confirmCode" data-code="${esc(j.code)}">Codes Match</button>`);
  }
  if (j?.asked && j.joined) return shell("Connected", `${from} and this computer now work together.`, "", `<button class="primary" data-act="closeWindow">Done</button>`);
  if (S) setTimeout(() => call("closeWindow"), 1500);
  return shell("Nothing is waiting", "This window will close.", "", "");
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
  let body = `<h2>Wait to Be Connected</h2>`, buttons = "";
  if (j.step === "waiting") {
    const own = hook("joinWait");
    body += typeof own === "string" ? own
      : spin("On one of your other computers, open Settings › Computers and press Connect beside this one.");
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
      : `<p class="note" style="margin:0">This computer stopped waiting. Close this and choose Wait to Be Connected again.</p>`;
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
  if (a && a.step === "asking" && a.helloSeq > 0 && S?.hello?.seq === a.helloSeq && !S.hello.active) {
    if (S.hello.code) { a.code = S.hello.code; a.step = "check"; }
    else { a.step = "failed"; a.error = S.hello.error || "It didn't answer. Try again."; }
  }
  if (a && a.step === "approving" && a.seq > 0 && S?.approving?.seq === a.seq && !S.approving.active) {
    if (S.approving.error) { a.error = S.approving.error; a.step = "failed"; }
    else a.step = "connected";
  }
}

// The app looks around the network in the background while a list of it is
// showing; this only reads what it has found, one read at a time.
let looking = false, aroundInFlight = false;
async function pollAround() {
  const showing = !!S?.gateway_up && ((VIEW === "settings" && ui.tab === "computers") || (VIEW === "setup" && ui.step === "computers"));
  if (showing !== looking) { looking = showing; call(showing ? "startAround" : "stopAround"); }
  if (!showing || aroundInFlight) return;
  aroundInFlight = true;
  try {
    const found = await call("around");
    if (found && JSON.stringify(found) !== JSON.stringify(ui.around)) { ui.around = found; render(); }
  } catch { /* keep what is showing */ }
  finally { aroundInFlight = false; }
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
    <ul class="points"><li>Can use your computers: their AI models now, and jobs if you allow them</li>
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
      : "Set up a model first: tray menu › Settings › AI Models.", false)}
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
  const views = { setup: viewSetup, settings: viewSettings, approve: viewApprove, connect: viewConnect, try: viewTry };
  // Drawing again keeps where the person was typing and had scrolled to.
  const at = document.activeElement, id = at?.id, from = at?.selectionStart, to = at?.selectionEnd;
  const places = [".scroll", ".found"].map((s) => [s, document.querySelector(s)?.scrollTop || 0]), tab = drawnTab;
  document.getElementById("app").innerHTML = (views[VIEW] || viewSettings)();
  drawnTab = ui.tab;
  if (tab === ui.tab) for (const [s, top] of places) { const el = document.querySelector(s); if (el && top) el.scrollTop = top; }
  const again = id && document.getElementById(id);
  if (again && again.tagName === "INPUT") { again.focus(); try { again.setSelectionRange(from, to); } catch { /* not a text field */ } }
}
let drawnTab = "";

async function refresh(force) {
  try { S = await call("state"); } catch { S = null; }
  trackPool();
  const json = JSON.stringify(S);
  // Don't redraw under someone's typing, or when nothing changed.
  const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName);
  if (force || (json !== lastJSON && !typing)) { lastJSON = json; render(); }
}

async function showActivity() {
  await call("showActivity", ui.stretch || "today", ui.activityApp || "");
  await refresh(true);
}

// Copies text, and says whether it worked.
async function copyText(text) {
  try { await navigator.clipboard.writeText(text); return true; } catch { /* try the older way */ }
  let done = false;
  const t = document.createElement("textarea");
  t.value = text; t.setAttribute("readonly", ""); t.style.cssText = "position:fixed;left:-9999px;top:0";
  document.body.appendChild(t); t.select();
  try { done = document.execCommand("copy"); } catch { /* nothing more to try */ }
  t.remove();
  return done;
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
  // Hello runs in the app's background; trackPool picks up the code.
  async connect(el) {
    const a = ui.add = { step: "asking", computer: { id: el.dataset.id, name: el.dataset.name }, code: "", seq: 0, helloSeq: 0, error: "" };
    ui.error = ""; render();
    try {
      const seq = await call("hello", a.computer.id);
      if (ui.add === a) a.helloSeq = seq;
    } catch (e) {
      if (ui.add !== a) return;
      a.step = "failed"; a.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again.");
      render();
    }
  },
  async approveComputer() {
    const a = ui.add; if (!a || a.step !== "check") return;
    a.step = "approving"; render();
    try { a.seq = await call("approvePool", a.computer.id); }
    catch (e) { a.step = "failed"; a.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    render();
  },
  cancelAdd() {
    if (!ui.add) return;
    if (ui.add.step === "asking") call("cancelHello");
    if (ui.add.step === "approving") call("cancelApprove");
    ui.add = null; render();
  },
  refuseConnect: () => act(() => call("rejectJoin"), () => call("closeWindow")),
  closeWindow: () => call("closeWindow"),
  async stretch(el) { ui.stretch = el.dataset.range; ui.allJobs = false; await showActivity(); },
  allJobs() { ui.allJobs = !ui.allJobs; render(); },
  clearActivity() {
    if (confirm("Clear all activity? Every answer count and finished job is forgotten. This can't be undone.")) act(() => call("clearActivity"));
  },
  findFor(el) { ui.find = { key: el.dataset.key, name: el.dataset.name, typed: el.dataset.name, on: "", found: [] }; render(); document.getElementById("findText")?.focus(); runFind(); },
  findCancel() { ui.find = null; render(); },
  getApp(el) { const d = ui.find; ui.find = null; act(() => call("getApp", d.key, el.dataset.on, el.dataset.app, el.dataset.name), pollFar); },
  openFar: (el) => act(() => call("openFar", el.dataset.key)),
  bringLogins(el) {
    if (confirm(`Bring your ${el.dataset.name} logins to ${el.dataset.to}? They go straight there over the encrypted connection between your computers. Anyone who can use your account on ${el.dataset.to} can then use them too.`)) act(() => call("bringLogins", el.dataset.key), pollFar);
  },
  stopJob: (el) => act(() => call("stopJob", el.dataset.id)),
  resumeSharing: () => act(() => call("resumeSharing")),
  pauseSharing: () => act(() => call("pauseSharing")),
  wakeComputer: (el) => act(() => call("wakeComputer", el.dataset.id)),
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
    const done = await copyText(link);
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
    if (ui.step === "welcome") ui.step = "computers";
    else if (ui.step === "computers") {
      if (S.status?.ollama?.ok) ui.step = "model"; else { ui.neededOllama = true; ui.step = "ollama"; }
    } else if (ui.step === "ollama") ui.step = "model";
    else if (ui.step === "model") ui.step = "ready";
    render();
  },
  // Leaves AI models for later.
  skipAI() { ui.step = "ready"; render(); },
  back() {
    ui.step = ui.step === "model" && ui.neededOllama && !S.status?.ollama?.ok ? "ollama" : ui.step === "computers" ? "welcome" : "computers";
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
  useElsewhere: (el) => act(() => call("setDefault", el.dataset.name)),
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
  newApp() { ui.newApp = { name: "" }; render(); document.getElementById("newAppName")?.focus(); },
  newAppDone() {
    if (ui.newApp?.busy) return; // closing now would lose a key that is already made
    ui.newApp = null; refresh(true);
  },
  async newAppMake() {
    const d = ui.newApp;
    if (!d || d.busy || d.key) return;
    d.name = document.getElementById("newAppName")?.value.trim() || "";
    if (!d.name) { d.error = "Type the app's name."; render(); return; }
    d.busy = true; d.error = ""; render();
    try { Object.assign(d, await call("addApp", d.name)); }
    catch (e) { d.error = String(e?.message || e || "Trace Engine couldn't finish that. Try again."); }
    d.busy = false; render();
  },
  async newAppCopy(el) {
    const d = ui.newApp, what = el.dataset.what;
    if (await copyText(what === "key" ? d.key : d.address + "/v1")) { d.copied = what; render(); }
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
  if (e.target.tagName === "SELECT") e.target.blur();
  if (a === "chooseApp") act(() => call("chooseApp", e.target.dataset.key, e.target.value), pollFar);
  if (a === "findOn") { ui.find.on = e.target.value; runFind(); }
  if (a === "shareApps") { ui.farShares = e.target.checked; act(() => call("shareApps", e.target.checked)); }
  if (a === "login") act(() => call("setOpenAtLogin", e.target.checked));
  if (a === "everyone") { ui.everyone = e.target.checked; runSearch(); }
  if (a === "rule") act(() => call("setRules", { [e.target.dataset.key]: e.target.checked }));
  if (a === "activityApp") { ui.activityApp = e.target.value; showActivity(); }
  if (a === "jobs") act(() => call("setJobs", e.target.checked));
  if (a === "findable") act(() => call("setFindable", e.target.checked));
  if (a === "appJobs") act(() => call("setAppJobs", e.target.dataset.id, e.target.checked));
  if (a === "rulePct") act(() => call("setRules", { max_memory_pct: Number(e.target.value) }));
  if (a === "setRoom") {
    const n = Number(e.target.value), m = installed().find((x) => x.name === e.target.dataset.name);
    const tight = m?.room?.options?.some((o) => o.tokens === n && !o.fits);
    if (tight && !confirm(`${tokens(n)} probably won't fit in ${here()}'s memory with ${m.name}, so answers could be slow. Use it anyway?`)) { render(); return; }
    act(() => call("setRoom", e.target.dataset.name, n));
  }
  if (a === "setDefault") { const name = e.target.value; confirmWhere(name, () => act(() => call("setDefault", name))); }
});

document.addEventListener("input", (e) => {
  if (e.target.id === "farSearch") { ui.farSearch = e.target.value; render(); }
  if (e.target.id === "findText" && ui.find) { ui.find.typed = e.target.value; runFind(); }
  if (e.target.id === "newAppName" && ui.newApp) ui.newApp.name = e.target.value;
});

document.addEventListener("toggle", (e) => {
  if (e.target.dataset?.act === "farRest" && !ui.farSearch) ui.farRest = e.target.open;
  if (e.target.dataset?.act === "askedBy") {
    const app = e.target.dataset.app;
    if (e.target.open) ui.askedBy = app; else if (ui.askedBy === app) ui.askedBy = "";
  }
  if (e.target.matches?.("details.advanced")) {
    ui.advancedOpen = e.target.open;
    if (ui.advancedOpen && !ui.results) runSearch();
  }
}, true);

document.addEventListener("keydown", (e) => {
  // Dialogs on the Computers tab. Enter never presses a button here, so the
  // code match is only ever confirmed by clicking. Escape is No while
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
  if (ui.find) {
    if (e.key === "Escape") actions.findCancel();
    return;
  }
  if (ui.newApp) {
    if (e.key === "Escape") actions.newAppDone();
    if (e.key === "Enter" && e.target.id === "newAppName") { e.preventDefault(); actions.newAppMake(); }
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
  if (VIEW === "connect") {
    if (e.key === "Enter") e.preventDefault();
    if (e.key === "Escape") actions.refuseConnect();
    return;
  }
  if (e.key === "Enter" && e.target.id === "query") runSearch();
  if (e.key === "Enter" && e.target.id === "link") actions.addLink();
  if (e.key === "Enter" && !e.shiftKey && e.target.id === "prompt") { e.preventDefault(); actions.ask(); }
  if (e.key === "Escape" && VIEW !== "setup") call("closeWindow");
});

refresh(true);
setInterval(refresh, 1000);
setInterval(pollAround, 1000);
setInterval(pollFar, 700);
