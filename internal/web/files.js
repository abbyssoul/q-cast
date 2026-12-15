"use strict";
// Names come from the tablet and from this computer's files. They are only ever
// put on the page as text, never as markup.

let key = null;
let entries = [];      // everything on the tablet, the top folder first
let byId = new Map();
let here = "";         // ID of the folder shown
let chosen = { files: [], folder: "" };
let chosenSeen = "";   // the last chosen state, to redraw only on a change
let resultSeq = -1;

let dead = false;      // the key doesn't work: q-cast was started again

async function post(path, body) {
  const answer = await ask(key, path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) });
  if (answer.status === 403) stale();
  nudge();
  return answer;
}

// stale says that this page belongs to an earlier start of q-cast, and takes away
// the buttons that can't work any more.
function stale(text) {
  dead = true;
  $("pick").hidden = $("send").hidden = $("status").hidden = true;
  $("entries").replaceChildren();
  $("trail").replaceChildren();
  message(text || (key ? "This page is from an earlier start of q-cast. Open it again: q-cast in the top bar, Browse files." : NO_KEY));
}

function cell(text, cls) {
  const td = document.createElement("td");
  if (cls) td.className = cls;
  if (text !== undefined) td.textContent = text;
  return td;
}

function size(n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + " MB";
  return Math.max(1, Math.round(n / 1e3)) + " kB";
}

function date(iso) {
  const d = new Date(iso);
  return isNaN(d) ? "" : d.toLocaleDateString();
}

const byName = (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
const topFolder = () => entries.find(e => e.folder && !e.parent);
const folders = () => entries.filter(e => e.folder).sort((a, b) => a.path.localeCompare(b.path));

function message(text, retry) {
  const m = $("message");
  m.textContent = text || "";
  if (retry) {
    const b = document.createElement("button");
    b.textContent = "Try again";
    b.onclick = load;
    m.append(" ", b);
  }
}

async function load() {
  message("Connecting to the tablet...");
  let answer;
  try {
    answer = await ask(key, "/files/list");
  } catch {
    return stale(GONE);
  }
  if (answer.status === 403) return stale();
  if (!answer.ok) return message(await answer.text(), true);
  entries = await answer.json();
  byId = new Map(entries.map(e => [e.id, e]));
  if (!byId.has(here)) here = topFolder() ? topFolder().id : "";
  message("");
  draw();
  drawSend();
}

function trail() {
  const nav = $("trail");
  nav.replaceChildren();
  const chain = [];
  for (let e = byId.get(here); e; e = byId.get(e.parent)) chain.unshift(e);
  chain.forEach((e, i) => {
    if (i) nav.append(Object.assign(document.createElement("span"), { textContent: " / " }));
    const b = document.createElement("button");
    b.textContent = e.name;
    b.onclick = () => { here = e.id; draw(); };
    nav.append(b);
  });
}

function draw() {
  const q = $("search").value.trim().toLowerCase();
  let list;
  if (q) {
    list = entries.filter(e => e.parent && e.name.toLowerCase().includes(q));
  } else {
    list = entries.filter(e => e.parent === here);
  }
  list.sort((a, b) => (b.folder - a.folder) || byName(a, b));
  $("trail").hidden = !!q;
  trail();
  const rows = list.map(e => {
    const tr = document.createElement("tr");
    const name = cell(e.name, "name");
    if (q) {
      const dir = byId.get(e.parent);
      if (dir) name.append(Object.assign(document.createElement("span"), { className: "path", textContent: dir.path }));
    }
    if (e.folder) {
      tr.className = "folder";
      name.onclick = () => { here = e.id; $("search").value = ""; draw(); };
      tr.append(name, cell("", "size"), cell("", "date"), cell("", "act"));
    } else {
      const act = cell(undefined, "act");
      const b = document.createElement("button");
      b.textContent = "Save...";
      b.onclick = () => post("/files/save", { id: e.id, name: e.name }).catch(() => stale(GONE));
      act.append(b);
      tr.append(name, cell(size(e.size), "size"), cell(date(e.modified), "date"), act);
    }
    return tr;
  });
  $("entries").replaceChildren(...rows);
  if (!rows.length && entries.length) message(q ? "Nothing on the tablet has that in its name." : "This folder is empty.");
  else if (entries.length) message("");
}

// taken reports whether a folder has a document of that name. The tablet doesn't
// tell upper and lower case apart there.
function taken(folder, name) {
  const n = name.toLowerCase();
  return entries.some(e => !e.folder && e.parent === folder && e.name.toLowerCase() === n);
}

function drawSend() {
  if (dead) return;
  const files = chosen.files || [];
  $("send").hidden = !files.length;
  if (!files.length) return;
  const select = $("folder");
  const want = select.value || chosen.folder;
  const options = folders().map(f => Object.assign(document.createElement("option"), { value: f.id, textContent: f.path }));
  select.replaceChildren(...options);
  if (!options.length) {
    select.append(Object.assign(document.createElement("option"), { value: "", textContent: "Connecting..." }));
  }
  select.value = byId.has(want) ? want : (topFolder() ? topFolder().id : "");
  const folder = select.value;
  let sendable = 0;
  const rows = files.map((f, i) => {
    const tr = document.createElement("tr");
    const act = cell(undefined, "act");
    if (f.problem) {
      act.className = "problem";
      act.textContent = f.problem;
    } else if (folder && taken(folder, f.name)) {
      sendable++;
      const s = document.createElement("select");
      s.id = "keep" + i;
      s.append(new Option("Name taken: skip", "skip"), new Option("Name taken: keep both", "keep"));
      act.append(s);
    } else {
      sendable++;
      act.textContent = "Ready";
    }
    tr.append(cell(f.name, "name"), cell(size(f.size), "size"), act);
    return tr;
  });
  $("chosen").replaceChildren(...rows);
  $("go").disabled = !sendable || !folder;
}

// Asking often costs little, but only matters while something happens: right
// after a click (the picker may stay open a while), and during a transfer.
let quickUntil = 0;
let busy = false;
let wakeUp = () => {};

function nudge() {
  quickUntil = Date.now() + 60000;
  wakeUp();
}

async function poll() {
  for (;;) {
    try {
      const [s, c] = await Promise.all([ask(key, "/files/status"), ask(key, "/files/chosen")]);
      if (s.status === 403) return stale();
      showStatus(await s.json());
      const text = await c.text();
      if (text !== chosenSeen) {
        chosenSeen = text;
        chosen = JSON.parse(text);
        drawSend();
      }
    } catch {
      // q-cast has quit. Started again, it has another address and key.
      return stale(GONE + " Open this page again from q-cast in the top bar.");
    }
    const quick = busy || Date.now() < quickUntil;
    await new Promise(done => { wakeUp = done; setTimeout(done, quick ? 400 : 2000); });
  }
}

function showStatus(t) {
  busy = t.busy;
  const text = t.busy ? t.text : t.result;
  $("status").hidden = !text;
  $("status-text").textContent = text || "";
  $("progress").hidden = !t.busy || !t.total;
  if (t.total) $("progress").value = t.done / t.total;
  if (!t.busy && t.seq !== resultSeq) {
    if (resultSeq >= 0) load(); // something was sent: show it
    resultSeq = t.seq;
  }
}

async function start() {
  key = await getKey();
  if (!key) return stale();
  $("search").oninput = draw;
  $("pick").onclick = () => post("/files/pick").catch(() => stale(GONE));
  $("folder").onchange = drawSend;
  $("cancel").onclick = () => post("/files/forget").catch(() => stale(GONE));
  $("go").onclick = () => {
    const keep = (chosen.files || []).map((_, i) => { const s = $("keep" + i); return !!s && s.value === "keep"; });
    post("/files/send", { folder: $("folder").value, keep }).catch(() => stale(GONE));
    $("send").hidden = true;
  };
  poll();
  load();
}

start();
