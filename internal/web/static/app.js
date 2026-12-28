"use strict";
// Warden panel. No framework and no third-party code: plain DOM, text only (never innerHTML
// with data), so nothing a player names themselves can run in the panel.
const $ = (id) => document.getElementById(id);
let me = null, csrf = "", range = "day";

function el(tag, text, cls) {
  const e = document.createElement(tag);
  if (text != null) e.textContent = text;
  if (cls) e.className = cls;
  return e;
}
function toast(msg) {
  const t = $("toast");
  t.textContent = msg; t.hidden = false;
  clearTimeout(toast.h); toast.h = setTimeout(() => (t.hidden = true), 5000);
}
function duration(s) {
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}
const when = (ts) => ts ? new Date(ts * 1000).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "–";

// One Warden can serve several game servers: the first at the root, the others under /s/<name>/.
// BASE is this panel's own folder, so every request goes to the server this page belongs to.
const BASE = (location.pathname.match(/^\/s\/[a-z0-9-]+\//) || ["/"])[0];
const at = (path) => BASE + path.replace(/^\//, "");

async function api(path, body, method) {
  const opt = body ? { method: "POST", headers: { "Content-Type": "application/json", "X-CSRF": csrf }, body: JSON.stringify(body) } : {};
  if (method) Object.assign(opt, { method, headers: { ...opt.headers, "X-CSRF": csrf } });
  const r = await fetch(at(path), { cache: "no-store", ...opt });
  let data = null;
  try { data = await r.json(); } catch (e) {}
  if (r.status === 401 && path !== "/api/login" && path !== "/api/setup") { showGate(false); throw new Error("signed out"); }
  if (!r.ok) throw Object.assign(new Error((data && data.error) || `Warden answered ${r.status}`), { data });
  return data;
}

// ---- sign-in and first-run setup
function showGate(noAccounts) {
  $("layout").hidden = true; $("signout").hidden = true; $("state").hidden = true; $("gate").hidden = false;
  $("gatetitle").textContent = "Sign in";
  $("gatesub").textContent = noAccounts ? "There are no accounts yet. The owner adds them on the server machine (Start menu: Palsforge Warden → Admins)." : "";
  for (const id of ["g-name", "g-pw", "gatebtn"]) $(id).hidden = !!noAccounts;
  for (const l of document.querySelectorAll("#gateform label")) l.hidden = !!noAccounts;
  $("g-name").focus();
}
$("gateform").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    const out = await api("/api/login", { name: $("g-name").value, password: $("g-pw").value, code: $("g-code").value });
    $("g-code").value = ""; $("codewrap").hidden = true;
    $("g-pw").value = ""; $("gatemsg").textContent = "";
    signedIn(out);
  } catch (err) {
    $("gatemsg").textContent = err.message;
    if (err.data && err.data.needCode) { $("codewrap").hidden = false; $("g-code").focus(); }
  }
});
$("security").addEventListener("click", async () => {
  let st; try { st = await api("/api/me/two-step/start", {}); } catch (e) { toast(e.message); return; }
  const code = await ask({ title: "Turn on two-step sign-in", text: `In your authenticator app (Google Authenticator, Microsoft Authenticator, 1Password…), add an account and type this key:\n\n${st.key.match(/.{1,4}/g).join(" ")}\n\nThen enter the 6-digit code it shows. From then on, signing in also asks for a code.`, label: "6-digit code", ok: "Turn on", required: true });
  if (!code) return;
  try { await api("/api/me/two-step/confirm", { code: code.trim() }); toast("Two-step sign-in is on."); } catch (e) { toast(e.message); }
});
$("signout").addEventListener("click", async () => { try { await api("/api/logout", {}); } catch (e) {} showGate(false); });

function signedIn(out) {
  me = out.user; csrf = out.csrf;
  $("gate").hidden = true; $("layout").hidden = false; $("signout").hidden = false; $("state").hidden = false;
  $("signout").textContent = `Sign out (${me.name})`;
  $("signout").hidden = !!out.local; // on the server machine there's nobody to sign out
  $("security").hidden = !!out.local;
  loadInstances();
  $("adminsnav").hidden = me.role !== "owner";
  $("settingsnav").hidden = me.role !== "owner";
  $("filesnav").hidden = me.role !== "owner";
  for (const id of ["b-save", "b-shutdown"]) $(id).hidden = me.role === "moderator";
  for (const e of document.querySelectorAll(".admin-only")) e.hidden = me.role === "moderator";
  api("/api/server").then(() => { $("servernav").hidden = false; $("backupsnav").hidden = false; $("logsnav").hidden = me.role === "moderator"; $("gamenav").hidden = me.role === "moderator"; $("modsnav").hidden = me.role === "moderator"; }).catch(() => {});
  api("/api/paldefender").then((pd) => { pdConnected = pd.connected && !pd.error; $("guildsnav").hidden = !pdConnected; }).catch(() => {});
  route(); refresh(); history();
  if (me.role !== "moderator") api("/api/setup-check").then((cs) => {
    const bad = cs.filter((c) => !c.ok);
    $("todo").hidden = !bad.length;
    $("todo").textContent = `Finish setting up: ${bad.length} thing${bad.length === 1 ? "" : "s"} to look at (${bad.slice(0, 3).map((c) => c.area.toLowerCase()).join(", ")}${bad.length > 3 ? "…" : ""}) →`;
  }).catch(() => {});
}

// ---- dialogs (one at a time, typed confirmation for anything that can't be undone)
function ask({ title, text, label, value = "", ok = "OK", required = false, confirmWord = "" }) {
  return new Promise((resolve) => {
    $("dlgtitle").textContent = title; $("dlgtext").textContent = text || "";
    $("dlglabel").textContent = label || ""; const inp = $("dlginput");
    inp.value = value; inp.hidden = !label; $("dlglabel").hidden = !label; inp.required = required;
    inp.placeholder = confirmWord ? `Type ${confirmWord} to confirm` : "";
    $("dlgok").textContent = ok;
    const d = $("dlg");
    d.onclose = () => {
      if (d.returnValue !== "ok") return resolve(null);
      if (confirmWord && inp.value.trim().toUpperCase() !== confirmWord) { toast("Not confirmed; nothing was done."); return resolve(null); }
      resolve(inp.value);
    };
    d.showModal(); if (label) inp.focus();
  });
}

async function doAction(name, body, done) {
  try { await api(`/api/action/${name}`, body); toast(done); refresh(); }
  catch (err) { toast(err.message); }
}
$("b-announce").addEventListener("click", async () => {
  const m = await ask({ title: "Announce to everyone in the game", label: "Message", ok: "Send", required: true });
  if (m) doAction("announce", { message: m }, "Announced.");
});
$("b-save").addEventListener("click", () => doAction("save", {}, "World saved."));
$("b-shutdown").addEventListener("click", async () => {
  const m = await ask({ title: "Shut the server down", text: "Players get a countdown in the game. If nothing restarts the server automatically, it stays off until someone starts it.", label: "Message to players", value: "The server is restarting in 60 seconds.", ok: "Shut down in 60 s" });
  if (m != null) doAction("shutdown", { seconds: 60, message: m }, "Shutting down in 60 seconds.");
});
async function kick(p) {
  const m = await ask({ title: `Kick ${p.name}?`, text: "They can join again straight away.", label: "Reason (they see it)", ok: "Kick" });
  if (m != null) doAction("kick", { userId: p.userId, name: p.name, message: m }, `${p.name} was kicked.`);
}
let pdConnected = false;
async function ban(p) {
  const m = await ask({ title: `Ban ${p.name}?`, text: "They can't join until someone unbans them." + (pdConnected ? " Start the reason with IP: to ban their IP address too (for players who come back on new accounts)." : ""), label: "Reason (they see it)", ok: "Ban" });
  if (m == null) return;
  const ip = pdConnected && /^ip:/i.test(m.trim());
  doAction("ban", { userId: p.userId, name: p.name, message: m.trim().replace(/^ip:\s*/i, ""), ip }, `${p.name} was banned${ip ? " (and their IP address)" : ""}.`);
}
async function message(p) {
  const m = await ask({ title: `Message ${p.name}`, text: "Only they see it, in their chat.", label: "Message", ok: "Send", required: true });
  if (m) doAction("message", { userId: p.userId, name: p.name, message: m }, "Sent.");
}
async function unban(p) { doAction("unban", { userId: p.userId, name: p.name }, `${p.name} was unbanned.`); }

// ---- dashboard
function render(st) {
  const state = $("state");
  if (!st.online) {
    state.classList.add("down");
    if (st.paused) {
      $("statetext").textContent = "Paused"; $("headline").textContent = "Paused: nobody was on.";
      $("subline").textContent = "It starts by itself when someone tries to join (their first try takes a minute).";
    } else if (st.stopped) {
      $("statetext").textContent = "Stopped"; $("headline").textContent = "The server is stopped.";
      $("subline").textContent = "Stopped on purpose (by an admin, a routine, or a restore in progress). Start it from the Server page.";
    } else {
      $("statetext").textContent = "Not answering"; $("headline").textContent = "The server isn't answering";
      $("subline").textContent = "Warden keeps checking and tells you if it stays down. Details: " + (st.error || "no answer");
    }
    return;
  }
  state.classList.remove("down");
  const m = st.metrics || {}, n = st.players.length;
  $("servername").textContent = st.server.servername || "";
  document.title = `Warden · ${st.server.servername || "Palworld"}`;
  $("statetext").textContent = `Online · ${st.server.version}`;
  $("headline").textContent = n === 0 ? "All quiet. Nobody is on right now." : `${n} ${n === 1 ? "player is" : "players are"} on.`;
  $("subline").textContent = m.serverfps >= 50 ? "The server is running smoothly." : m.serverfps ? "The server is running slower than usual." : "";
  $("players").textContent = `${m.currentplayernum ?? n} / ${m.maxplayernum ?? "?"}`;
  $("fps").textContent = m.serverfps != null ? Number(m.serverfps).toFixed(0) : "–";
  $("fpsnote").textContent = m.serverframetime != null ? `${Number(m.serverframetime).toFixed(1)} ms per frame` : "";
  $("uptime").textContent = m.uptime != null ? duration(m.uptime) : "–";
  $("daysnote").textContent = m.days != null ? `Day ${m.days} in the world` : "";
  $("bases").textContent = m.basecampnum ?? "–";
  const rows = $("playerrows"); rows.replaceChildren();
  if (n === 0) { const tr = el("tr"); const td = el("td", "Nobody is online.", "empty"); td.colSpan = 6; tr.append(td); rows.append(tr); }
  for (const p of st.players) {
    const tr = el("tr");
    const acts = el("td", null, "acts");
    if (pdConnected) { const msg = el("button", "Message", "small"); msg.onclick = () => message(p); acts.append(msg); }
    if (pdConnected && me.role !== "moderator") { const d = el("a", "Details", "small"); d.href = `#/player?id=${encodeURIComponent(p.userId)}`; acts.append(d); }
    const k = el("button", "Kick", "small warn"); k.onclick = () => kick(p); acts.append(k);
    if (me.role !== "moderator") { const b = el("button", "Ban", "small danger"); b.onclick = () => ban(p); acts.append(b); }
    tr.append(el("td", p.name, "strong"), el("td", p.guild || "–"), el("td", String(p.level), "num"), el("td", p.platform), el("td", `${Math.round(p.ping)} ms`, "num"), acts);
    rows.append(tr);
  }
}

// Small SVG line chart drawn from the samples; gaps where the server was down.
function chart(box, samples, key, label, color, maxHint) {
  const W = Math.max(260, Math.round(box.clientWidth || 760)), H = 96, P = 28; // 1 unit = 1 px: labels stay readable
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", `0 0 ${W} ${H}`); svg.setAttribute("preserveAspectRatio", "none");
  box.replaceChildren(el("div", label, "chartlabel"), svg);
  if (samples.length < 2) { box.append(el("p", "Not enough history yet. Warden records a point every minute.", "note")); return; }
  const t0 = samples[0].ts, t1 = samples[samples.length - 1].ts;
  const max = Math.max(maxHint, ...samples.map((s) => s[key] || 0));
  const x = (t) => P + ((t - t0) / Math.max(1, t1 - t0)) * (W - P - 4);
  const y = (v) => H - 14 - (v / max) * (H - 26);
  for (const v of [0, max]) {
    const g = document.createElementNS(ns, "text");
    g.setAttribute("x", 2); g.setAttribute("y", y(v) + 4); g.setAttribute("class", "axis"); g.textContent = Math.round(v);
    svg.append(g);
  }
  let d = "", prev = null;
  for (const s of samples) {
    if (!s.online) { prev = null; continue; }
    d += `${prev ? "L" : "M"}${x(s.ts).toFixed(1)},${y(s[key] || 0).toFixed(1)} `;
    prev = s;
  }
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", d); path.setAttribute("fill", "none"); path.setAttribute("stroke", color); path.setAttribute("stroke-width", "2");
  path.setAttribute("vector-effect", "non-scaling-stroke");
  svg.append(path);
}
async function history() {
  try {
    const h = await api(`/api/history?range=${range}`);
    $("hist").textContent = range === "day" ? "The last 24 hours" : "The last 7 days";
    chart($("chart-players"), h, "players", "Players online", "var(--accent)", 4);
    chart($("chart-fps"), h, "fps", "Server FPS", "var(--chart2)", 60);
    chart($("chart-cpu"), h, "cpu", "The machine's CPU, %", "var(--soft)", 100);
    chart($("chart-net"), h, "netOut", "Sent to players, KB/s", "var(--chart2)", 10);
    const down = h.filter((s) => !s.online).length;
    $("histnote").textContent = down ? `The server didn't answer for about ${down} minute${down === 1 ? "" : "s"} in this period.` : "";
  } catch (e) {}
}
for (const [id, r] of [["r-day", "day"], ["r-week", "week"]]) $(id).addEventListener("click", () => {
  range = r; $("r-day").setAttribute("aria-pressed", r === "day"); $("r-week").setAttribute("aria-pressed", r === "week"); history();
});

// ---- players (roster), activity, admins
let roster = [];
function renderRoster() {
  const q = $("rsearch").value.trim().toLowerCase();
  const rows = $("rosterrows"); rows.replaceChildren();
  const f = $("rfilter").value, now = Date.now() / 1000;
  const inWorld = roster.filter((p) => p.inWorld).length, unseen = roster.filter((p) => p.unseen).length;
  $("rcount").textContent = inWorld ? `${inWorld} ${inWorld === 1 ? "player has" : "players have"} joined this world, by the game's own saves${unseen ? `; Warden never saw ${unseen} of them online (they played while Warden wasn't running)` : ""}.` : "";
  const list = roster.filter((p) => (!q || p.name.toLowerCase().includes(q)) && (f === "all" || (f === "week" ? p.lastSeen && now - p.lastSeen < 7 * 86400 : !p.unseen && now - p.lastSeen > 30 * 86400)));
  if (!list.length) { const tr = el("tr"); const td = el("td", roster.length ? "No match." : "Nobody yet. Players appear here once Warden has seen them online.", "empty"); td.colSpan = 7; tr.append(td); rows.append(tr); }
  // Progress check: level per hour played, against everyone else's (works at any XP rate).
  const rate = (p) => p.level / Math.max(p.seconds / 3600, 0.25);
  const rates = roster.filter((p) => !p.unseen && p.seconds >= 3600 && p.level > 1).map(rate).sort((a, b) => a - b);
  const median = rates.length >= 5 ? rates[Math.floor(rates.length / 2)] : 0;
  for (const p of list) {
    if (p.unseen) { // known only from the game: no account ID yet, so only the danger zone
      const tr = el("tr"), name = el("td", p.name, "strong"), acts = el("td", null, "acts");
      if (p.guild) name.append(el("div", p.guild, "note"));
      if (me.role !== "moderator" && p.playerUid) { const m = el("a", "Manage", "small"); m.href = `#/player?uid=${encodeURIComponent(p.playerUid)}`; acts.append(m); }
      tr.append(name, el("td", "–"), el("td", "–", "num"), el("td", p.firstSeen ? when(p.firstSeen) : "unknown"), el("td", "not seen by Warden"), el("td", "–", "num"), acts);
      rows.append(tr); continue;
    }
    const tr = el("tr"); const acts = el("td", null, "acts");
    const fast = median > 0 && p.level >= 15 && rate(p) > 4 * median;
    if (me.role !== "moderator") {
      const b = el("button", p.banned ? "Unban" : "Ban", p.banned ? "small" : "small danger");
      b.onclick = () => (p.banned ? unban(p) : ban(p)).then(loadRoster);
      acts.append(b);
    }
    const name = el("td", p.name, "strong"); if (p.banned) name.append(el("span", "banned", "tag"));
    if (fast) { const t = el("span", "worth a look", "tag warn"); t.title = `Level ${p.level} after ${duration(p.seconds)} played: over 4 times as fast as the usual player here. Could be a cheat, or just a very keen player.`; name.append(t); }
    if (p.noCharacter) { const t = el("span", "no character in this world", "tag"); t.title = "Their character is gone from this world (wiped, or the world changed). If they join again, the game makes them a new one."; name.append(t); }
    if (p.note) name.append(el("div", p.note, "note"));
    if (allowSet.has(p.userId)) name.append(el("span", "allowed", "tag"));
    if (me.role !== "moderator") { const ab = el("button", allowSet.has(p.userId) ? "Disallow" : "Allow", "small"); ab.onclick = () => setAllow(p.userId, !allowSet.has(p.userId)); acts.append(ab); }
    if (me.role !== "moderator" && (p.playerUid || pdConnected)) { const m = el("a", "Manage", "small"); m.href = `#/player?id=${encodeURIComponent(p.userId)}${p.playerUid ? "&uid=" + encodeURIComponent(p.playerUid) : ""}`; acts.append(m); }
    if (me.role !== "moderator" && !p.banned) {
      const fb = el("button", "Forget", "small");
      fb.onclick = async () => {
        if (await ask({ title: `Forget ${p.name}?`, text: "Removes them from Warden's player list: time played, level and notes. It doesn't touch the game. If they join again, they show up as new.", ok: "Forget" }) == null) return;
        try { await api("/api/players/forget", { userId: p.userId }); toast("Forgotten."); loadRoster(); } catch (e) { toast(e.message); }
      };
      acts.append(fb);
    }
    const nb = el("button", p.note ? "Edit note" : "Note", "small");
    nb.onclick = async () => { const t = await ask({ title: `Note about ${p.name}`, text: "Only admins see it.", label: "Note", value: p.note || "", ok: "Save" }); if (t == null) return; try { await api("/api/players/note", { userId: p.userId, note: t }); loadRoster(); } catch (e) { toast(e.message); } };
    acts.append(nb);
    const played = el("td", duration(p.seconds), "num"); if (p.allSeconds && p.allSeconds > p.seconds) played.title = `In this world. All worlds: ${duration(p.allSeconds)}, first seen ${when(p.allFirstSeen)}.`;
    tr.append(name, el("td", p.platform), el("td", String(p.level), "num"), el("td", when(p.firstSeen)), el("td", when(p.lastSeen)), played, acts);
    rows.append(tr);
  }
}
let allowSet = new Set();
async function setAllow(id, on) { try { await api("/api/allow", { userId: id, on }); toast(on ? "Allowed." : "Taken off the allow-list."); loadRoster(); } catch (e) { toast(e.message); } }
async function loadAllow() {
  try {
    const a = await api("/api/allow"); allowSet = new Set(a.players.map((x) => x.userId));
    $("allownote").textContent = a.on ? "On: only these players can stay on the server; anyone else is kicked as they join." : "Off: anyone can join. Turn it on in Warden settings once the people you want are on the list.";
    $("allowform").hidden = me.role === "moderator";
    const rows = $("allowrows"); rows.replaceChildren();
    if (!a.players.length) { const tr = el("tr"); const td = el("td", "Nobody yet. Add players from the list above, or by their ID.", "empty"); td.colSpan = 4; tr.append(td); rows.append(tr); }
    for (const x of a.players) {
      const tr = el("tr"), acts = el("td", null, "acts");
      if (me.role !== "moderator") { const b = el("button", "Remove", "small"); b.onclick = () => setAllow(x.userId, false); acts.append(b); }
      tr.append(el("td", x.name || x.userId, "strong"), el("td", when(x.added)), el("td", x.by || "–"), acts); rows.append(tr);
    }
  } catch (e) {}
}
$("allowform").addEventListener("submit", (e) => { e.preventDefault(); const v = $("allowid").value.trim(); if (v) setAllow(v, true).then(() => { $("allowid").value = ""; }); });
async function loadRoster() { await loadAllow(); try { roster = await api("/api/roster"); renderRoster(); } catch (e) {} loadBans(); }
const SRC = { palworld: "The game", paldefender: "PalDefender" };
async function loadBans() {
  try {
    const bans = await api("/api/bans"), rows = $("banrows"); rows.replaceChildren();
    if (!bans.length) { const tr = el("tr"); const td = el("td", "Nobody is banned.", "empty"); td.colSpan = 4; tr.append(td); rows.append(tr); }
    for (const b of bans) {
      const tr = el("tr"), acts = el("td", null, "acts");
      if (me.role !== "moderator" && !b.ip) {
        const u = el("button", "Unban", "small");
        u.onclick = async () => { try { await api("/api/bans/lift", { source: b.source, id: b.id }); toast("Unbanned."); loadRoster(); } catch (e) { toast(e.message); } };
        acts.append(u);
      }
      tr.append(el("td", b.name || b.id, "strong"), el("td", SRC[b.source] || b.source), el("td", b.ip ? "IP address ban (lift it in PalDefender)" : (b.reason || "–")), acts);
      rows.append(tr);
    }
  } catch (e) {}
}
$("rfilter").addEventListener("change", () => renderRoster());
$("rsearch").addEventListener("input", renderRoster);
async function loadAudit() {
  try {
    const a = await api("/api/audit"); const rows = $("auditrows"); rows.replaceChildren();
    if (!a.length) { const tr = el("tr"); const td = el("td", "Nothing yet.", "empty"); td.colSpan = 4; tr.append(td); rows.append(tr); }
    for (const e of a) {
      const what = el("td", e.action + (e.target ? ` ${e.target}` : "")); if (!e.ok) what.append(el("span", "failed", "tag bad"));
      const tr = el("tr"); tr.append(el("td", when(e.ts)), el("td", e.who, "strong"), what, el("td", e.detail)); rows.append(tr);
    }
  } catch (e) {}
}
async function loadKeys() {
  try {
    const k = await api("/api/keys"), rows = $("keyrows"); rows.replaceChildren();
    if (!k.length) { const tr = el("tr"); const td = el("td", "No keys yet.", "empty"); td.colSpan = 5; tr.append(td); rows.append(tr); }
    for (const x of k) {
      const tr = el("tr"), acts = el("td", null, "acts"), b = el("button", "Revoke", "small danger");
      b.onclick = async () => { if (await ask({ title: `Revoke ${x.name}?`, text: "Anything using it stops working at once.", ok: "Revoke" }) == null) return; try { await api("/api/keys/revoke", { name: x.name }); toast("Revoked."); loadKeys(); } catch (e) { toast(e.message); } };
      acts.append(b); tr.append(el("td", x.name, "strong"), el("td", x.role), el("td", when(x.created)), el("td", x.lastUsed ? when(x.lastUsed) : "never"), acts); rows.append(tr);
    }
  } catch (e) {}
}
$("keyform").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    const r = await api("/api/keys", { name: $("key-name").value.trim(), role: $("key-role").value });
    $("key-name").value = ""; loadKeys();
    await ask({ title: "Here's the key", text: "Copy it now: it's shown only once. Anyone with it can act as this key, so keep it like a password.", label: "API key", value: r.key, ok: "Done" });
  } catch (err) { toast(err.message); }
});
async function loadUsers() {
  loadKeys();
  try {
    const u = await api("/api/users"); const rows = $("userrows"); rows.replaceChildren();
    if (!u.length) { const tr = el("tr"); const td = el("td", "No remote accounts yet. On this machine you never need one.", "empty"); td.colSpan = 6; tr.append(td); rows.append(tr); }
    for (const x of u) {
      const tr = el("tr"), acts = el("td", null, "acts"), b = el("button", "Remove", "small danger");
      b.onclick = async () => { const ok = await ask({ title: `Remove ${x.name}?`, text: "They're signed out at once and can't sign in again.", label: "Type REMOVE to confirm", confirmWord: "REMOVE", ok: "Remove" }); if (ok == null) return; try { await api("/api/users/remove", { name: x.name }); toast("Removed."); loadUsers(); } catch (e) { toast(e.message); } };
      acts.append(b);
      if (x.twoStep) { const off = el("button", "Turn off two-step", "small"); off.onclick = async () => { try { await api("/api/users/two-step-off", { name: x.name }); toast("Two-step sign-in is off for " + x.name + "."); loadUsers(); } catch (e) { toast(e.message); } }; acts.prepend(off); }
      tr.append(el("td", x.name, "strong"), el("td", x.role), el("td", x.twoStep ? "On" : "Off"), el("td", when(x.created)), el("td", when(x.lastLogin)), acts); rows.append(tr);
    }
  } catch (e) {}
}
$("adduser").addEventListener("submit", async (e) => {
  e.preventDefault();
  try { await api("/api/users", { name: $("nu-name").value, password: $("nu-pw").value, role: $("nu-role").value }); $("nu-pw").value = ""; $("nu-msg").textContent = ""; toast("Admin added."); loadUsers(); }
  catch (err) { $("nu-msg").textContent = err.message; }
});

// ---- server control, nightly routine, backups
const size = (n) => n > 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n > 1 << 20 ? `${(n / (1 << 20)).toFixed(0)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`;
const when2 = (iso) => iso ? new Date(iso).toLocaleString([], { weekday: "short", hour: "numeric", minute: "2-digit" }) : "–";
async function loadWorlds() {
  try {
    const r = await api("/api/worlds"), rows = $("worldrows"); rows.replaceChildren();
    $("world-new").parentElement.hidden = me.role !== "owner";
    for (const w of r.worlds) {
      const tr = el("tr"), acts = el("td", null, "acts"), name = el("td", w.label || w.id.slice(0, 8) + "…", "strong");
      name.title = w.id;
      if (w.active) name.append(el("span", w.size ? "running" : "starts fresh next time", "tag"));
      const lb = el("button", w.label ? "Rename" : "Name it", "small");
      lb.onclick = async () => { const t = await ask({ title: "Name this world", text: "Only shown in Warden, e.g. Season 1.", label: "Name", value: w.label || "", ok: "Save" }); if (t == null) return; try { await api("/api/worlds/label", { id: w.id, label: t }); loadWorlds(); } catch (e) { toast(e.message); } };
      acts.append(lb);
      if (!w.active && me.role === "owner") { const sw = el("button", "Switch to it", "small"); sw.onclick = () => switchWorld(w.id, w.label || w.id.slice(0, 8)); acts.append(sw); }
      tr.append(name, el("td", w.size ? String(w.players) : "–", "num"), el("td", w.size ? size(w.size) : "–", "num"), el("td", w.size ? when2(w.modified) : "–"), acts); rows.append(tr);
    }
    if (!r.worlds.length) { const tr = el("tr"); const td = el("td", "No world yet: the server makes one the first time it starts.", "empty"); td.colSpan = 5; tr.append(td); rows.append(tr); }
  } catch (e) {}
}
async function switchWorld(id, label) {
  const fresh = id === "new";
  const m = await ask({ title: fresh ? "Start a fresh world?" : `Switch to ${label}?`, text: (fresh ? "Players start over on a new map. The current world is kept and you can switch back to it." : "The current world is kept and you can switch back to it.") + " Warn players this many minutes ahead (0 = now):", label: "Minutes", value: "5", ok: fresh ? "Start fresh" : "Switch" });
  if (m == null) return;
  try { await api("/api/worlds/switch", { id, minutes: Math.max(0, Math.min(60, parseInt(m, 10) || 0)) }); toast("Switching: warnings, save, backup, then the switch. The run appears under Recent runs."); } catch (e) { toast(e.message); }
}
$("world-new").addEventListener("click", () => switchWorld("new"));
async function loadConn() {
  try {
    const r = await api("/api/connection"), ul = $("conn"); ul.replaceChildren();
    for (const c of r.checks) { const li = el("li", null, c.State === "note" ? "info" : c.State); li.append(el("b", c.Area + ":"), el("span", c.Text)); ul.append(li); }
  } catch (e) { $("conn").replaceChildren(el("li", e.message, "note")); }
}
async function loadServer() {
  loadWorlds(); if (me.role !== "moderator") loadConn();
  try {
    const s = await api("/api/server"), h = s.host;
    $("srv-state").textContent = h.running ? "Running" : "Stopped";
    $("srv-mode").textContent = h.mode === "supervise" ? "Warden runs it and restarts it after a crash" : "Run by another program; Warden starts and stops it";
    $("srv-build").textContent = s.build || "–";
    $("srv-update").textContent = s.update ? "Updated by the nightly routine" : "Updates are off";
    $("srv-next").textContent = s.nextRun ? when2(s.nextRun) : "Off";
    $("srv-nightly").textContent = s.nightly.enabled ? `Warnings ${s.nightly.warnMinutes.join(", ")} min before` : "Turn it on in Warden settings";
    $("srv-crashes").textContent = h.crashes24h;
    $("srv-mem").textContent = s.memory ? `${(s.memory / (1 << 30)).toFixed(1)} GB` : "–";
    if (s.machine) { $("srv-cpu").textContent = `${Math.round(s.machine.cpuPercent)}% CPU`; $("srv-ram").textContent = s.machine.memTotal ? `${(s.machine.memUsed / (1 << 30)).toFixed(1)} of ${(s.machine.memTotal / (1 << 30)).toFixed(0)} GB memory in use` : ""; }
    if (s.disk && s.disk.total) { const free = s.disk.free / (1 << 30); $("srv-ram").textContent += `${$("srv-ram").textContent ? "; " : ""}${free.toFixed(0)} GB free on the server's drive${free < 20 ? " (low: backups may fail)" : ""}`; }
    $("srv-memnote").textContent = s.health && s.health.memoryLimitGB ? `Restarts with warnings above ${s.health.memoryLimitGB} GB` : "No memory limit set";
    $("srv-paused").textContent = h.pausedTill && new Date(h.pausedTill) > new Date() ? `Restarts paused until ${when2(h.pausedTill)}` : "";
    $("srv-head").textContent = s.routineRunning ? "The nightly routine is running…" : "Server";
    $("srv-sub").textContent = s.offsite ? "" : "Backups are kept on this machine only. Add a second place (backups.offsite) so a dead disk can't take them.";
    if (me.role !== "moderator") api("/api/setup-check").then((cs) => {
      const ul = $("checks"); ul.replaceChildren();
      cs.sort((a, b) => (a.ok - b.ok) || (b.warn - a.warn));
      const good = [];
      for (const c of cs) { const li = el("li", null, c.ok ? "ok" : c.warn ? "warn" : "bad"); li.append(el("b", c.area + ":"), el("span", c.detail)); if (c.ok) good.push(li); else ul.append(li); }
      if (good.length) {
        const d = el("details", null, "passed"), sm = el("summary", `${good.length} thing${good.length === 1 ? "" : "s"} look${good.length === 1 ? "s" : ""} good`), inner = el("ul", null, "checks");
        inner.append(...good); d.append(sm, inner); const li = el("li", null, "plain"); li.append(d); ul.append(li);
      }
    }).catch(() => {});
    try {
      const pd = await api("/api/paldefender");
      $("pd-card").hidden = pd.connected || !pd.installed; // connected: the setup check says so already
      pdConnected = pd.connected && !pd.error;
      $("pd-state").textContent = pd.connected ? (pd.error ? `Connected, but: ${pd.error}` : `Connected: ${pd.version}. Guilds, exact map positions, private messages and IP bans are on.`) : "Installed, not connected. Connecting turns its API on for this machine only and gives Warden its own token; it takes effect after the server's next restart.";
      $("pd-connect").hidden = pd.connected || me.role !== "owner";
    } catch (e) {}
    const runs = await api("/api/runs"), box = $("runs"); box.replaceChildren();
    if (!runs.length) box.append(el("p", "No runs yet.", "note"));
    for (const r of runs.slice(0, 10)) {
      const d = el("details", null, "run"), sm = el("summary");
      sm.append(el("span", r.ok ? "Completed" : "Problems", r.ok ? "tag" : "tag bad"), el("span", ` ${r.kind} · ${when(r.started)}`));
      d.append(sm);
      const t = el("table", null, "stack"), tb = el("tbody");
      for (const st of (r.report.steps || [])) { const tr = el("tr"); tr.append(el("td", st.ok ? "✓" : "✗", st.ok ? "" : "bad"), el("td", st.name, "strong"), el("td", st.detail || "")); tb.append(tr); }
      t.append(tb); d.append(t); box.append(d);
    }
    const ev = await api("/api/events"), rows = $("eventrows"); rows.replaceChildren();
    if (!ev.length) { const tr = el("tr"); const td = el("td", "Nothing yet.", "empty"); td.colSpan = 3; tr.append(td); rows.append(tr); }
    for (const e of ev.slice(0, 50)) { const tr = el("tr"); tr.append(el("td", when(e.ts), "nowrap"), el("td", e.kind, "strong"), el("td", e.text, "wrap")); rows.append(tr); }
  } catch (e) {}
}
$("pd-connect").addEventListener("click", async () => {
  const ok = await ask({ title: "Connect PalDefender?", text: "Warden turns PalDefender's API on (this machine only), creates its own token, and restarts itself. PalDefender picks it up at the server's next restart.", label: "Type CONNECT to confirm", confirmWord: "CONNECT", ok: "Connect" });
  if (ok == null) return;
  try { await api("/api/paldefender/connect", {}); toast("Connected. Warden is restarting."); setTimeout(() => location.reload(), 4000); } catch (e) { toast(e.message); }
});
$("b-start").addEventListener("click", async () => { try { await api("/api/server/start", {}); toast("Starting the server."); setTimeout(loadServer, 3000); } catch (e) { toast(e.message); } });
$("b-stop").addEventListener("click", async () => {
  const ok = await ask({ title: "Stop the server?", text: "Players are told it is stopping. It stays off until someone starts it.", label: "Type STOP to confirm", confirmWord: "STOP", ok: "Stop" });
  if (ok == null) return;
  try { await api("/api/server/stop", {}); toast("The server is stopped."); loadServer(); } catch (e) { toast(e.message); }
});
$("b-routine").addEventListener("click", async () => {
  const ok = await ask({ title: "Run the nightly routine now?", text: "Players get warnings, then the world is saved, the server stops, is backed up and updated, and starts again. Type NOW to run it without the warnings, or RUN to include them.", label: "RUN or NOW" });
  if (ok == null) return;
  const w = ok.trim().toUpperCase();
  if (w !== "RUN" && w !== "NOW") { toast("Not confirmed; nothing was done."); return; }
  try { await api("/api/routine/run", { warn: w === "RUN", update: true }); toast("The routine has started."); setTimeout(loadServer, 2000); } catch (e) { toast(e.message); }
});
async function loadBackups() {
  try {
    const resp = await api("/api/backups"), places = resp.places || [], box = $("bk-places"); box.replaceChildren();
    if (resp.sizeWarning) {
      const w = resp.sizeWarning, c = el("section", null, "card problem");
      const mb = (n) => n >= 1048576 ? `${(n / 1048576).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`;
      c.append(el("h2", "A backup is much smaller than usual"),
        el("p", `${w.name} (${when2(w.at)}) is ${mb(w.size)}; the backups before it were about ${mb(w.usual)}. That is expected after a fresh world or a wipe. If nothing like that happened, the world may have been lost or replaced: check it before restoring anything.`),
        el("p", w.kept ? `Warden is keeping ${w.kept}, the last normal-sized backup, from being pruned (marked "kept" below).` : "Warden couldn't find a normal-sized backup to keep.", "note"));
      if (me.role !== "moderator") {
        const b = el("button", "It was expected: dismiss", "btn"); b.type = "button";
        b.onclick = async () => { try { await api("/api/backups/size-warning/dismiss", {}); toast("Dismissed. From now on, backups made after today set the usual size."); loadBackups(); } catch (e) { toast(e.message); } };
        c.append(b);
      }
      box.append(c);
    }
    if ((resp.remotes || []).length) {
      const c = el("section", null, "card"); c.append(el("h2", "Other machines and cloud storage"), el("p", "Each new backup is sent here, read back and checked; old ones are removed by the same rules as here.", "note"));
      const ul = el("ul", null, "checks");
      for (const r of resp.remotes) {
        const li = el("li", null, !r.at || r.at.startsWith("0001") ? "info" : r.ok ? "ok" : "bad");
        li.append(el("b", r.name + ":"), el("span", !r.at || r.at.startsWith("0001") ? "no copy yet (the next backup goes here)" : r.ok ? `last copy ${when2(r.at)}, read back and checked` : `the last copy failed ${when2(r.at)}: ${r.error}`));
        ul.append(li);
      }
      c.append(ul); box.append(c);
    }
    places.forEach((p, i) => {
      const c = el("section", null, "card");
      c.append(el("h2", i === 0 ? "On this machine" : "Second place"), el("p", p.dir, "note mono"));
      if (p.error) c.append(el("p", p.error, "problem"));
      const t = el("table", null, "stack"), tb = el("tbody");
      const hr = el("tr"); for (const h of ["Backup", "Kind", "Made", "Size", "Checked", ""]) hr.append(el("th", h)); const th = el("thead"); th.append(hr); t.append(th);
      if (!p.archives.length) { const tr = el("tr"); const td = el("td", "None yet.", "empty"); td.colSpan = 6; tr.append(td); tb.append(tr); }
      for (const a of p.archives) {
        const tr = el("tr"), acts = el("td", null, "acts");
        if (me.role === "owner") { const d = el("a", "Download", "small"); d.href = at(`/api/backups/download?place=${i}&name=${encodeURIComponent(a.name)}`); d.setAttribute("download", a.name); acts.append(d); }
        if (me.role === "owner" && a.kind === "data") { const b = el("button", "Restore…", "small warn"); b.onclick = () => restore(i, a.name); acts.append(b); }
        if (a.pinned) {
          const tag = el("span", "kept", "tag"); tag.title = a.pinned; acts.prepend(tag);
          if (me.role === "owner") { const u = el("button", "Stop keeping", "small"); u.onclick = async () => { try { await api("/api/backups/unpin", { place: i, name: a.name }); toast("Retention handles it again."); loadBackups(); } catch (e) { toast(e.message); } }; acts.append(u); }
        }
        tr.append(el("td", a.name, "mono"), el("td", a.kind === "server" ? "Whole server" : a.kind === "state" ? "Warden's own data" : "World, settings, mods"), el("td", when2(a.when)), el("td", size(a.size), "num"), el("td", a.sha256 ? "✓ checksum" : "–"), acts); tb.append(tr);
      }
      t.append(tb); const w = el("div", null, "tablewrap"); w.tabIndex = 0; w.setAttribute("role", "region"); w.setAttribute("aria-label", "Table (scrolls sideways on small screens)"); w.append(t); c.append(w); box.append(c);
    });
  } catch (e) {}
}
async function restore(place, name) {
  let pv;
  try { pv = await api(`/api/backups/preview?place=${place}&name=${encodeURIComponent(name)}`); } catch (e) { toast(e.message); return; }
  const what = `${pv.files} files (${size(pv.bytes)}): ${pv.worlds.length} world${pv.worlds.length === 1 ? "" : "s"}${pv.settings ? ", the server settings" : ""}${pv.modFiles ? `, ${pv.modFiles} mod files` : ""}.`;
  const ok = await ask({ title: `Restore ${name}?`, text: `It holds ${what} Players are warned, the server stops, a safety backup of the world as it is now is made, the current folders are kept aside, and the server starts again on the restored world.`, label: "Type RESTORE to confirm", confirmWord: "RESTORE", ok: "Restore" });
  if (ok == null) return;
  try { await api("/api/backups/restore", { place, name }); toast("Restoring. Follow it on the Server page."); location.hash = "#/server"; } catch (e) { toast(e.message); }
}
$("b-backup").addEventListener("click", async () => {
  toast("Backing up… this can take a minute.");
  try { const r = await api("/api/backups/now", {}); toast(`Backed up: ${r.made.join(", ")}`); loadBackups(); } catch (e) { toast(e.message); }
});

// ---- map: a plain grid in the game's coordinates (the map artwork is Pocketpair's, so it isn't used)
let mapBases = [];
async function drawMap() {
  let st; try { st = await api("/api/status"); } catch (e) { return; }
  if (pdConnected) { try { mapBases = (await api("/api/guilds")).flatMap((g) => (g.camps || []).map((c) => ({ x: Math.round(c.map_pos.X ?? c.map_pos.x), y: Math.round(c.map_pos.Y ?? c.map_pos.y), guild: g.name }))); } catch (e) { mapBases = []; } }
  const ns = "http://www.w3.org/2000/svg", svg = document.createElementNS(ns, "svg");
  const ps = st.players || [];
  const on = new Set(ps.map((p) => p.userId));
  let off = []; try { off = (await api("/api/positions")).filter((p) => !on.has(p.userId)).slice(0, 50); } catch (e) {}
  let lo = -1000, hi = 1000; // the island's usual extent; grow to fit anyone outside it
  for (const p of [...ps, ...off, ...mapBases.map((b) => ({ mapX: b.x, mapY: b.y }))]) { lo = Math.min(lo, p.mapX - 50, p.mapY - 50); hi = Math.max(hi, p.mapX + 50, p.mapY + 50); }
  const S = 800, k = S / (hi - lo), px = (v) => (v - lo) * k, py = (v) => S - (v - lo) * k;
  svg.setAttribute("viewBox", `0 0 ${S} ${S}`);
  const line = (x1, y1, x2, y2, c) => { const l = document.createElementNS(ns, "line"); l.setAttribute("x1", x1); l.setAttribute("y1", y1); l.setAttribute("x2", x2); l.setAttribute("y2", y2); l.setAttribute("class", c); svg.append(l); };
  const text = (x, y, t, c) => { const e = document.createElementNS(ns, "text"); e.setAttribute("x", x); e.setAttribute("y", y); e.setAttribute("class", c); e.textContent = t; svg.append(e); };
  for (let v = Math.ceil(lo / 250) * 250; v <= hi; v += 250) {
    line(px(v), 0, px(v), S, v === 0 ? "axis0" : "grid"); line(0, py(v), S, py(v), v === 0 ? "axis0" : "grid");
    text(px(v) + 3, S - 4, v, "gridlbl"); text(3, py(v) - 3, v, "gridlbl");
  }
  for (const b of mapBases) {
    const r = document.createElementNS(ns, "rect"); r.setAttribute("x", px(b.x) - 5); r.setAttribute("y", py(b.y) - 5); r.setAttribute("width", 10); r.setAttribute("height", 10); r.setAttribute("class", "base"); svg.append(r);
    text(px(b.x) + 8, py(b.y) + 4, b.guild, "baselbl");
  }
  for (const p of off) {
    const c = document.createElementNS(ns, "circle"); c.setAttribute("cx", px(p.mapX)); c.setAttribute("cy", py(p.mapY)); c.setAttribute("r", 5); c.setAttribute("class", "dot off"); svg.append(c);
    const t = document.createElementNS(ns, "title"); t.textContent = `${p.name}, last seen ${when(p.lastSeen)}`; c.append(t);
  }
  for (const p of ps) {
    const c = document.createElementNS(ns, "circle"); c.setAttribute("cx", px(p.mapX)); c.setAttribute("cy", py(p.mapY)); c.setAttribute("r", 7); c.setAttribute("class", "dot"); svg.append(c);
    text(px(p.mapX) + 10, py(p.mapY) + 4, p.name, "dotlbl");
  }
  $("map").replaceChildren(svg);
  const rows = $("maprows"); rows.replaceChildren();
  if (!ps.length) { const tr = el("tr"); const td = el("td", "Nobody is online.", "empty"); td.colSpan = 3; tr.append(td); rows.append(tr); }
  for (const p of ps) { const tr = el("tr"); tr.append(el("td", p.name, "strong"), el("td", `${p.mapX}, ${p.mapY}`, "num"), el("td", String(p.level), "num")); rows.append(tr); }
  for (const p of off.slice(0, 20)) { const tr = el("tr"); tr.append(el("td", `${p.name} (offline, ${when(p.lastSeen)})`), el("td", `${p.mapX}, ${p.mapY}`, "num"), el("td", "–", "num")); rows.append(tr); }
}
setInterval(() => { if (me && !$("view-map").hidden) drawMap(); }, 10000);

// ---- guilds and one player's details (PalDefender)
async function loadGuilds() {
  try {
    const gs = await api("/api/guilds"), rows = $("guildrows"); rows.replaceChildren();
    if (!gs.length) { const tr = el("tr"); const td = el("td", "No guilds yet.", "empty"); td.colSpan = 5; tr.append(td); rows.append(tr); }
    const idle = parseInt($("g-idle").value, 10) || 0;
    gs.sort((a, b) => (b.Level || 0) - (a.Level || 0));
    let shown = 0;
    for (const g of gs) {
      const days = g.lastSeen ? (Date.now() / 1000 - g.lastSeen) / 86400 : Infinity;
      if (idle && days < idle) continue;
      shown++;
      const tr = el("tr");
      const bases = el("td", null, "num");
      for (const c of g.camps || []) {
        const pos = `${Math.round(c.map_pos.X ?? c.map_pos.x)}, ${Math.round(c.map_pos.Y ?? c.map_pos.y)}`;
        const line = el("div", pos);
        if (me.role === "owner") {
          const del = el("button", "Delete", "small danger"); del.type = "button";
          del.setAttribute("aria-label", `Delete ${g.name || "this guild"}'s base at ${pos}`);
          del.onclick = () => deleteBase(g, c, pos);
          line.append(" ", del);
        }
        bases.append(line);
      }
      if (!(g.camps || []).length) bases.textContent = "none";
      tr.append(el("td", g.name || "(unnamed)", "strong"), el("td", String(g.Level ?? "–"), "num"), el("td", (g.admin && g.admin.name) || "–"), el("td", String(g.member_count ?? "–"), "num"),
        el("td", g.lastSeen ? ago(g.lastSeen) : "unknown"), bases);
      rows.append(tr);
    }
    if (gs.length && !shown) { const tr = el("tr"); const td = el("td", `No guild has been idle that long.`, "empty"); td.colSpan = 6; tr.append(td); rows.append(tr); }
  } catch (e) { toast(e.message); }
}
async function deleteBase(g, c, pos) {
  const name = g.name || "this guild";
  const ok = await ask({ title: `Delete ${name}'s base at ${pos}?`, text: `Its buildings, the Pals working there and everything in its chests are removed from the world. Warden makes a backup first, so restoring that backup brings it back (along with everything else since). ${g.lastSeen ? "The guild last played " + ago(g.lastSeen) + "." : "Warden hasn't seen this guild's members play."}`, label: "Type DELETE to confirm", confirmWord: "DELETE", ok: "Back up and delete" });
  if (ok == null) return;
  toast("Backing up, then deleting…");
  try {
    const r = await api("/api/guilds/delete-base", { camp: c.id, guild: name });
    const d = r.deleted || {};
    toast(`Deleted: ${d.Buildings ?? 0} buildings, ${d.BaseCampPals ?? 0} Pals, ${d.ItemCount ?? 0} items. Backup: ${(r.backup || []).join(", ")}`);
    loadGuilds();
  } catch (e) { toast(e.message); }
}
$("g-idle").addEventListener("change", loadGuilds);
// A readable tree of whatever PalDefender returns (its formats vary by version). Text only.
function tree(v, depth = 0) {
  if (v == null || typeof v !== "object") return el("span", String(v));
  const entries = Array.isArray(v) ? v.map((x, i) => [String(i + 1), x]) : Object.entries(v);
  if (!entries.length) return el("span", "(none)", "note");
  const list = el("dl", null, "tree");
  for (const [k, x] of entries.slice(0, 300)) {
    if (x && typeof x === "object" && depth < 4) {
      const d = el("details"); if (depth < 1) d.open = true;
      d.append(el("summary", Array.isArray(v) ? (x.Name || x.name || x.ItemID || x.PalID || x.CharacterID || k) : k), tree(x, depth + 1));
      list.append(d);
    } else { list.append(el("dt", k), el("dd", typeof x === "object" ? JSON.stringify(x) : String(x))); }
  }
  return list;
}
let detailFor = null;
async function loadPlayer(id, uid = "") {
  const find = () => roster.find((p) => (id && p.userId === id) || (uid && p.playerUid === uid));
  if (!find()) { try { roster = await api("/api/roster"); } catch (e) {} } // opened straight from a link
  detailFor = find() || { userId: id, name: id || uid, playerUid: uid };
  if (!detailFor.playerUid && uid) detailFor.playerUid = uid;
  if (me.role !== "moderator") { loadDanger(); loadMove(); }
  // Gifts, technology and PalDefender's details all work by account ID.
  for (const sel of ["#view-player .herorow .actions", "#pd-online", "#pd-grant", "#pd-techs"]) { const n = document.querySelector(sel); if (n) n.hidden = !id || me.role === "moderator"; }
  if (!id) { $("pd-name").textContent = detailFor.name; $("pd-sub").textContent = "Warden hasn't seen this player online, so it has no account ID for them: PalDefender's details and gifts need one."; $("pd-detail").replaceChildren(); $("pd-progress").replaceChildren(); return; }
  loadGiveInfo();
  $("pd-name").textContent = detailFor.name; $("pd-sub").textContent = "Loading from PalDefender…";
  const box = $("pd-detail"); box.replaceChildren();
  try {
    const d = await api(`/api/players/detail?userId=${encodeURIComponent(id)}`);
    $("pd-sub").textContent = (d.errors || []).length ? `Some parts couldn't be read: ${d.errors.join("; ")}` : "Inventory, Pals and progression, as PalDefender reports them.";
    showProgress(d.progression);
    for (const [title, part] of [["Inventory", d.inventory], ["Pals", d.pals]]) {
      const c = el("section", null, "card"); c.append(el("h2", title), part ? tree(part) : el("p", "Not available.", "note")); box.append(c);
    }
  } catch (e) { $("pd-sub").textContent = e.message; }
  if (me.role !== "moderator") loadTechs();
  // PalDefender acts through the player's live game: offline, everything here would fail.
  let online = false;
  try { online = ((await api("/api/status")).players || []).some((p) => p.userId === id); } catch (e) {}
  for (const b of document.querySelectorAll("#view-player .actions button, #pd-grant button, #pd-techs button")) b.disabled = !online;
  $("pd-online").textContent = online ? `${detailFor.name} is online: gifts and technology changes reach them at once.` : `${detailFor.name} is offline. Giving and technology changes work while they're in the game (PalDefender works through their live game).`;
}
// Progression in plain words, with everything else PalDefender reports below it.
function showProgress(raw) {
  const box = $("pd-progress"); box.replaceChildren();
  const c = el("section", null, "card"); c.append(el("h2", "Progression"));
  const pr = raw && (raw.Progression || raw);
  if (!pr || !pr.Player) { c.append(el("p", "Not available (the player may be offline).", "note")); box.append(c); return; }
  const cur = pr.Currencies || {}, bos = pr.Bosses || {}, cap = pr.Captures || {};
  const stats = el("div", null, "stats");
  const stat = (label, v) => { const d = el("div"); d.append(el("span", label, "note"), el("b", v == null ? "–" : Number(v).toLocaleString())); stats.append(d); };
  stat("Level", pr.Player.level); stat("Experience", pr.Player.exp); stat("Unspent stat points", pr.Player.unusedStatusPoints);
  stat("Technology points", cur.technologyPoints); stat("Ancient technology points", cur.ancientTechnologyPoints);
  stat("Bosses beaten", bos.totalBossDefeatCount); stat("Pals caught", cap.tribeCaptureCount);
  c.append(stats);
  const rel = Object.entries(cur.relics || {}).filter(([, v]) => v);
  if (rel.length) c.append(el("p", "Relics: " + rel.map(([k, v]) => `${k} ${v}`).join(", "), "note"));
  const more = el("details"); more.append(el("summary", "Everything else PalDefender reports (bosses, captures, activities)"), tree(pr)); c.append(more);
  box.append(c);
}
let techs = [];
async function loadTechs() {
  if (!detailFor) return;
  $("pt-sum").textContent = "Loading…"; $("pt-rows").replaceChildren();
  try {
    const t = await api(`/api/players/techs?userId=${encodeURIComponent(detailFor.userId)}`);
    techs = t.unlocked || [];
    $("pt-sum").textContent = `${techs.length} unlocked${t.total ? ` of ${t.total}` : ""}. Technology IDs are listed at paldeck.cc/technology.`;
    drawTechs();
  } catch (e) { techs = []; $("pt-sum").textContent = e.message.charAt(0).toUpperCase() + e.message.slice(1) + "."; }
}
function drawTechs() {
  const q = $("pt-find").value.trim().toLowerCase(), rows = $("pt-rows"); rows.replaceChildren();
  for (const id of techs.filter((x) => !q || x.toLowerCase().includes(q)).slice(0, 300)) {
    const tr = el("tr"), acts = el("td", null, "acts"), b = el("button", "Forget", "small"); b.type = "button";
    b.setAttribute("aria-label", `Forget ${id}`); b.onclick = () => setTechs(false, false, [id]);
    acts.append(b); tr.append(el("td", id, "mono"), acts); rows.append(tr);
  }
}
async function setTechs(learn, all, ids) {
  if (!detailFor) return;
  try {
    const r = await api("/api/players/techs", { userId: detailFor.userId, name: detailFor.name, learn, all, ids, reason: $("pg-why").value.trim() });
    const res = r.result || {};
    const n = learn ? (res.UnlockedCount ?? (res.Unlocked || []).length) : (res.ForgottenCount ?? 0);
    toast(`${learn ? "Learned" : "Forgot"} ${n} technolog${n === 1 ? "y" : "ies"}${(res.Skipped || []).length ? `; ${res.Skipped.length} skipped` : ""}.`);
    loadTechs();
  } catch (e) { toast(e.message); }
}
const techIDs = () => $("pt-ids").value.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
$("pt-find").addEventListener("input", drawTechs);
$("pt-learn").addEventListener("click", () => { const ids = techIDs(); if (ids.length) setTechs(true, false, ids); else toast("Type one or more technology IDs first."); });
$("pt-forget").addEventListener("click", () => { const ids = techIDs(); if (ids.length) setTechs(false, false, ids); else toast("Type one or more technology IDs first."); });
$("pt-learn-all").addEventListener("click", async () => { if (await ask({ title: `Unlock every technology for ${detailFor.name}?`, text: "Every recipe becomes available to them at once.", ok: "Learn all" }) != null) setTechs(true, true, []); });
$("pt-forget-all").addEventListener("click", async () => { if (await ask({ title: `Forget every technology for ${detailFor.name}?`, text: "All their unlocked recipes are removed. Points they spent aren't given back.", label: "Type FORGET to confirm", confirmWord: "FORGET", ok: "Forget all" }) != null) setTechs(false, true, []); });
let giveInfo = null;
async function loadGiveInfo() {
  if (giveInfo || me.role === "moderator") return;
  try {
    giveInfo = await api("/api/paldefender/give-info");
    const box = $("pg-relics"); box.replaceChildren();
    for (const r of giveInfo.relics || []) { const d = el("div"); const i = el("input"); i.type = "number"; i.min = "0"; i.max = "1000"; i.id = `pg-r-${r}`; i.dataset.relic = r; i.placeholder = "0"; const l = el("label", r.replace(/([a-z])([A-Z])/g, "$1 $2")); l.htmlFor = i.id; d.append(l, i); box.append(d); }
    $("pd-give-tpl").hidden = !(giveInfo.templates || []).length;
  } catch (e) {}
}
$("pd-grant").addEventListener("submit", async (e) => {
  e.preventDefault(); if (!detailFor) return;
  const num = (id) => parseInt($(id).value, 10) || 0;
  const relics = {}; for (const i of document.querySelectorAll("#pg-relics input")) { const v = parseInt(i.value, 10) || 0; if (v > 0) relics[i.dataset.relic] = v; }
  const body = { userId: detailFor.userId, name: detailFor.name, exp: num("pg-exp"), tech: num("pg-tech"), ancient: num("pg-anc"), relics, reason: $("pg-why").value.trim() };
  if (!body.exp && !body.tech && !body.ancient && !Object.keys(relics).length) { toast("Fill in at least one amount."); return; }
  try {
    const r = await api("/api/action/progress", body); toast(`Gave ${r.gave}.`);
    for (const i of document.querySelectorAll("#pd-grant input[type=number]")) i.value = "";
    loadPlayer(detailFor.userId);
  } catch (err) { toast(err.message); }
});
async function giveEgg() {
  if (!detailFor) return;
  const what = await ask({ title: `Give ${detailFor.name} an egg`, text: "Egg item, the Pal inside, its level and how many, e.g. PalEgg_Fire_01 Foxparks 12 1. Egg item IDs are listed at paldeck.cc.", label: "Egg, Pal, level, count", ok: "Give", required: true });
  if (!what) return;
  const [id, pal, lv, n] = what.trim().split(/\s+/);
  try { const r = await api("/api/action/give", { userId: detailFor.userId, name: detailFor.name, kind: "egg", id, pal, level: parseInt(lv || "1", 10), count: parseInt(n || "1", 10), reason: $("pg-why").value.trim() }); toast(`Gave ${r.gave}.`); } catch (e) { toast(e.message); }
}
async function giveTemplate() {
  if (!detailFor || !giveInfo) return;
  const list = giveInfo.templates || [];
  const v = await ask({ title: `Give ${detailFor.name} a Pal template`, text: `Templates on this server: ${list.join(", ")}`, label: "Template name", value: list[0] || "", ok: "Give", required: true });
  if (!v) return;
  try { const r = await api("/api/action/give", { userId: detailFor.userId, name: detailFor.name, kind: "template", id: v.trim().replace(/\.json$/i, ""), reason: $("pg-why").value.trim() }); toast(`Gave ${r.gave}.`); } catch (e) { toast(e.message); }
}
$("pd-give-egg").addEventListener("click", giveEgg);
$("pd-give-tpl").addEventListener("click", giveTemplate);
async function give(kind) {
  if (!detailFor) return;
  const what = await ask({ title: kind === "item" ? `Give ${detailFor.name} an item` : `Give ${detailFor.name} a Pal`, text: kind === "item" ? "Type the item's game ID and how many, e.g. Money 5000 or PalSphere_Legend 10." : "Type the Pal's game ID and level, e.g. Anubis 30.", label: kind === "item" ? "Item and count" : "Pal and level", ok: "Give", required: true });
  if (!what) return;
  const [id, n] = what.trim().split(/\s+/);
  const reason = await ask({ title: "Why?", text: "It goes in the activity log.", label: "Reason", value: "event prize", ok: "Give" });
  if (reason == null) return;
  try { const r = await api("/api/action/give", { userId: detailFor.userId, name: detailFor.name, kind, id, count: parseInt(n || "1", 10), level: parseInt(n || "1", 10), reason }); toast(`Gave ${r.gave}.`); loadPlayer(detailFor.userId); } catch (e) { toast(e.message); }
}
$("pd-give-item").addEventListener("click", () => give("item"));
$("pd-give-pal").addEventListener("click", () => give("pal"));

// ---- the player page's danger zone: reset a character, or wipe a player from the world
let danger = null, dangerPoll = null;
const DZ_KIND = { reset: "Reset character", wipe: "Full wipe" };
const dzKind = () => (document.querySelector("input[name=dz-kind]:checked") || {}).value || "reset";
function dzReport(r) {
  if (!r) return "";
  const parts = [];
  if (r.character_removed) parts.push("their character");
  if (r.pals_removed) parts.push(`${r.pals_removed} Pal${r.pals_removed === 1 ? "" : "s"}`);
  if (r.item_containers_removed) parts.push(`${r.item_containers_removed} inventory container${r.item_containers_removed === 1 ? "" : "s"}`);
  if (r.pal_containers_removed) parts.push(`party and Pal box (${r.pal_containers_removed})`);
  if (r.guild_removed) parts.push(`their guild "${r.guild_name}"${r.guild_chest_removed ? " and its chest" : ""}`);
  if (r.left_guild) parts.push(`their place in "${r.guild_name}"${r.new_admin ? " (the next member now leads it)" : ""}`);
  if (r.builds_removed) parts.push(`${r.builds_removed} thing${r.builds_removed === 1 ? "" : "s"} they built outside any base (${Object.entries(r.build_kinds || {}).map(([k, n]) => n > 1 ? `${n}× ${k}` : k).join(", ")})${r.build_containers_removed ? ", with what was stored in them" : ""}`);
  if (r.slots_cleared) parts.push(`${r.slots_cleared} slot${r.slots_cleared === 1 ? "" : "s"} elsewhere that held their Pals`);
  return parts.length ? "Removes " + parts.join(", ") + "." : "";
}
function dzUpdate() {
  if (!danger) return;
  const p = danger.preview, wipe = dzKind() === "wipe";
  $("dz-go").textContent = wipe ? "Stop, back up and wipe" : "Stop, back up and reset";
  $("dz-wipe-why").textContent = wipe && p.dryRun ? `${p.wipeWhy ? p.wipeWhy + " " : ""}${dzReport(p.dryRun)}` : (p.wipeWhy || "");
}
async function loadDanger() {
  const box = $("pd-danger"); box.hidden = true; $("dz-result").replaceChildren(); clearInterval(dangerPoll);
  danger = null;
  const uid = detailFor && detailFor.playerUid;
  if (!uid) return;
  try { danger = await api(`/api/players/danger?uid=${encodeURIComponent(uid)}`); }
  catch (e) { danger = null; return; } // no server control here: no danger zone
  box.hidden = false;
  if (!danger.preview) { // e.g. their character was just reset: only the earlier actions (and undo)
    $("dz-state").textContent = danger.error.charAt(0).toUpperCase() + danger.error.slice(1) + ".";
    $("dz-form").hidden = true; dzHistory(danger.actions || []);
    const keep = danger; danger = null; if (!(keep.actions || []).length) box.hidden = true; return;
  }
  $("dz-form").hidden = false;
  const p = danger.preview;
  if (p.name && (!detailFor.name || detailFor.name === uid)) { detailFor.name = p.name; $("pd-name").textContent = p.name; }
  $("dz-state").textContent = `${p.name || "This player"} has ${p.files.length} save file${p.files.length === 1 ? "" : "s"} in the running world${p.guild ? `, in the guild "${p.guild}"` : ""}. The server is ${p.running ? "running: it stops for this and starts again after" : "stopped: it stays stopped"}.`;
  const w = $("dz-wipe"); w.disabled = !p.wipeAvailable; w.closest(".dz-opt").classList.toggle("off", !p.wipeAvailable);
  if (!p.wipeAvailable) document.querySelector("input[name=dz-kind][value=reset]").checked = true;
  const ban = $("dz-ban"), canBan = p.canBan && p.running && !!detailFor.userId;
  ban.disabled = !canBan; if (!canBan) ban.checked = false;
  $("dz-ban-note").textContent = canBan ? "" : !detailFor.userId ? "Banning needs their account ID, which Warden learns when it sees them online." : !p.running ? "Banning goes through the running game: start the server to ban them with this." : "";
  $("dz-confirm-label").textContent = p.name ? `Type their name, ${p.name}, to confirm` : `Type their player ID, ${p.confirm}, to confirm`;
  $("dz-confirm").value = "";
  dzUpdate();
  dzHistory(danger.actions || []);
}
function dzHistory(list) {
  const ul = $("dz-history"); ul.replaceChildren();
  if (!list.length) { ul.append(el("li", "None.", "info")); return; }
  for (const r of list) {
    const ok = r.state === "done" || r.state === "undone";
    const li = el("li", null, r.state === "failed" ? "bad" : r.state === "running" || r.state === "undoing" ? "info" : "ok");
    const state = { done: "done", failed: "failed", running: "in progress", undoing: "being undone", undone: `undone${r.undoneBy ? " by " + r.undoneBy : ""}` }[r.state] || r.state;
    li.append(el("b", `${DZ_KIND[r.kind] || r.kind}: ${state}`), el("span", `${new Date(r.at).toLocaleString()} by ${r.by}${r.backup ? `; backup ${r.backup}` : ""}${r.error ? `; ${r.error}` : ""}${r.banned ? "; banned" : ""}`));
    if (ok && r.state === "done") {
      const u = el("button", "Undo…", "small"); u.type = "button"; u.style.marginLeft = "8px"; u.onclick = () => dzUndo(r); li.append(u);
    }
    ul.append(li);
  }
}
function dzShow(r) {
  const box = $("dz-result"); box.replaceChildren();
  const c = el("div", null, r.state === "failed" ? "problem" : "card");
  const head = { running: "Working…", undoing: "Undoing…", done: `${DZ_KIND[r.kind]}: done.`, undone: "Undone: the files are back.", failed: `${DZ_KIND[r.kind]} didn't go through: ${r.error || "see the steps"}. Nothing that failed was left half-changed.` }[r.state] || r.state;
  c.append(el("p", head, "strong"));
  if (r.report && r.state === "done") c.append(el("p", dzReport(r.report).replace(/^Removes/, "Removed")));
  const ul = el("ul", null, "checks");
  for (const s of r.steps || []) { const li = el("li", null, s.ok ? "ok" : "bad"); li.append(el("b", s.name), el("span", s.detail || "")); ul.append(li); }
  c.append(ul);
  if (r.state === "done" && r.files && r.files.length) { const u = el("button", "Undo…", "btn"); u.type = "button"; u.onclick = () => dzUndo(r); c.append(u); }
  box.append(c);
}
function dzFollow(id) {
  clearInterval(dangerPoll);
  dangerPoll = setInterval(async () => {
    try {
      const r = await api(`/api/players/danger/action?id=${encodeURIComponent(id)}`);
      dzShow(r);
      if (r.state !== "running" && r.state !== "undoing") { clearInterval(dangerPoll); const keep = $("dz-result").firstChild; await loadDanger(); if (keep) $("dz-result").append(keep); loadRoster(); }
    } catch (e) { clearInterval(dangerPoll); toast(e.message); }
  }, 1500);
}
async function dzUndo(r) {
  const text = r.kind === "wipe"
    ? "Puts Level.sav and their files back exactly as they were before the wipe: everything that happened in the world since then (everyone's progress) is lost. The server stops, Warden backs up what's there now, puts the files back and starts the server."
    : "Puts their character back as it was before the reset. Anything they did on a new character since is lost. The server stops, Warden backs up what's there now, puts the files back and starts the server.";
  if (await ask({ title: `Undo the ${DZ_KIND[r.kind].toLowerCase()} of ${r.name || "this player"}?`, text: text + (r.banned ? " They stay banned; lift the ban on the Players page if they may come back." : ""), ok: "Stop, back up and undo" }) == null) return;
  try { const u = await api("/api/players/danger/undo", { id: r.id }); dzShow(u); dzFollow(u.id); } catch (e) { toast(e.message); }
}
for (const i of document.querySelectorAll("input[name=dz-kind]")) i.addEventListener("change", dzUpdate);
$("dz-form").addEventListener("submit", async (e) => {
  e.preventDefault(); if (!danger || !detailFor) return;
  const p = danger.preview, kind = dzKind(), typed = $("dz-confirm").value.trim();
  if (typed.toLowerCase() !== p.confirm.toLowerCase()) { toast(`Type ${p.confirm} exactly to confirm; nothing was done.`); $("dz-confirm").focus(); return; }
  try {
    const r = await api("/api/players/danger", { kind, playerUid: p.playerUid, userId: detailFor.userId || "", confirm: typed, ban: $("dz-ban").checked, reason: $("dz-reason").value.trim() });
    $("dz-confirm").value = ""; dzShow(r); dzFollow(r.id);
  } catch (err) { toast(err.message); }
});

// ---- the player page's "Move character": an admin moves a character to another login
let mvPreview = null, mvPoll = null;
const mvUID = (s) => { s = (s || "").trim().replace(/-/g, "").toUpperCase(); return /^[0-9A-F]{32}$/.test(s) ? s : ""; };
async function loadMove() {
  const box = $("pd-move"); box.hidden = true; clearInterval(mvPoll); mvPreview = null;
  $("mv-preview").replaceChildren(); $("mv-result").replaceChildren(); $("mv-go-box").hidden = true; $("mv-to").value = "";
  const uid = detailFor && detailFor.playerUid;
  if (!uid) return;
  let data;
  try { data = await api(`/api/players/move?from=${encodeURIComponent(uid)}`); } catch (e) { return; } // no server control here
  const list = $("mv-list"); list.replaceChildren();
  for (const p of roster) { if (p.playerUid && p.playerUid !== uid) { const o = el("option"); o.value = p.playerUid; o.label = p.name || p.playerUid; list.append(o); } }
  box.hidden = false; mvHistory(data.moves || []);
}
function mvHistory(list) {
  const ul = $("mv-history"); ul.replaceChildren();
  if (!list.length) { ul.append(el("li", "None.", "info")); return; }
  for (const r of list) {
    const li = el("li", null, r.state === "failed" ? "bad" : r.state === "running" || r.state === "undoing" ? "info" : "ok");
    const state = { done: "done", failed: "failed", running: "in progress", undoing: "being undone", undone: `undone${r.undoneBy ? " by " + r.undoneBy : ""}` }[r.state] || r.state;
    li.append(el("b", `${r.fromName || r.fromUid} to ${r.toUid}${r.swap ? " (traded places)" : ""}: ${state}`), el("span", `${new Date(r.at).toLocaleString()} by ${r.by}${r.backup ? `; backup ${r.backup}` : ""}${r.error ? `; ${r.error}` : ""}`));
    if (r.state === "done") { const u = el("button", "Undo…", "small"); u.type = "button"; u.style.marginLeft = "8px"; u.onclick = () => mvUndo(r); li.append(u); }
    ul.append(li);
  }
}
function mvShow(r) {
  const box = $("mv-result"); box.replaceChildren();
  const c = el("div", null, r.state === "failed" ? "problem" : "card");
  const head = { running: "Working…", undoing: "Undoing…", done: "Moved.", undone: "Undone: the files are back.", failed: `The move didn't go through: ${r.error || "see the steps"}. Nothing that failed was left half-done.` }[r.state] || r.state;
  c.append(el("p", head, "strong"));
  const ul = el("ul", null, "checks");
  for (const s of r.steps || []) { const li = el("li", null, s.ok ? "ok" : "bad"); li.append(el("b", s.name), el("span", s.detail || "")); ul.append(li); }
  c.append(ul);
  if (r.state === "done" && r.files && r.files.length) { const u = el("button", "Undo…", "btn"); u.type = "button"; u.onclick = () => mvUndo(r); c.append(u); }
  box.append(c);
}
function mvFollow(id) {
  clearInterval(mvPoll);
  mvPoll = setInterval(async () => {
    try {
      const r = await api(`/api/players/move/action?id=${encodeURIComponent(id)}`);
      mvShow(r);
      if (r.state !== "running" && r.state !== "undoing") { clearInterval(mvPoll); const keep = $("mv-result").firstChild; await loadMove(); if (keep) $("mv-result").append(keep); loadRoster(); }
    } catch (e) { clearInterval(mvPoll); toast(e.message); }
  }, 1500);
}
async function mvUndo(r) {
  const text = "Puts the files back exactly as they were before the move: everything that happened in the world since then (everyone's progress) is lost. The server stops, Warden backs up what's there now, puts the files back and starts the server.";
  if (await ask({ title: `Undo the move of ${r.fromName || "this character"}?`, text, ok: "Stop, back up and undo" }) !== true) return;
  try { const u = await api("/api/players/move/undo", { id: r.id }); mvShow(u); mvFollow(u.id); } catch (e) { toast(e.message); }
}
$("mv-check").addEventListener("click", async () => {
  if (!detailFor) return;
  const to = mvUID($("mv-to").value), pv = $("mv-preview"); pv.replaceChildren(); $("mv-go-box").hidden = true; mvPreview = null;
  if (!to) { toast("A player ID is 32 hex digits (pick one from the list or paste it)."); $("mv-to").focus(); return; }
  try {
    const d = await api(`/api/players/move?from=${encodeURIComponent(detailFor.playerUid)}&to=${encodeURIComponent(to)}`);
    if (!d.preview) { pv.append(el("p", d.error || "That can't be done.", "problem")); return; }
    const p = d.preview; mvPreview = { ...p, toUid: to };
    const c = el("div", null, "card");
    c.append(el("p", `${p.from.name || "This character"} (${p.from.uid}) moves to ${p.to.uid}${p.swap ? `, where ${p.to.name || "another character"} is now: the two trade places` : p.to.hasCharacter ? "" : ", which has no character yet"}.`, "strong"));
    for (const n of p.notes || []) c.append(el("p", n, "note"));
    pv.append(c);
    $("mv-confirm-label").textContent = p.from.name ? `Type the character's name, ${p.from.name}, to confirm` : `Type the old player ID, ${p.confirm}, to confirm`;
    $("mv-confirm").value = ""; $("mv-go-box").hidden = false;
  } catch (e) { toast(e.message); }
});
$("mv-form").addEventListener("submit", async (e) => {
  e.preventDefault(); if (!mvPreview || !detailFor) return;
  const typed = $("mv-confirm").value.trim();
  if (typed.toLowerCase() !== mvPreview.confirm.toLowerCase()) { toast(`Type ${mvPreview.confirm} exactly to confirm; nothing was done.`); $("mv-confirm").focus(); return; }
  try {
    const r = await api("/api/players/move", { fromUid: detailFor.playerUid, toUid: mvPreview.toUid, confirm: typed, reason: $("mv-reason").value.trim() });
    $("mv-confirm").value = ""; mvShow(r); mvFollow(r.id);
  } catch (err) { toast(err.message); }
});

// ---- the game's settings
let game = null;
async function loadGame() {
  try {
    game = await api("/api/game-settings");
    const box = $("g-groups"); box.replaceChildren();
    const groups = [...new Set(game.catalog.map((o) => o.group))];
    for (const g of groups) {
      const card = el("section", null, "card form wide"); card.append(el("h2", g));
      for (const o of game.catalog.filter((x) => x.group === g)) {
        const id = "g-" + o.key, cur = game.values[o.key];
        const lab = el("label", o.label); lab.htmlFor = id;
        let input;
        if (o.type === "bool") { input = el("select"); for (const [v, t] of [["True", "On"], ["False", "Off"]]) { const op = el("option", t); op.value = v; input.append(op); } input.value = /^true$/i.test(cur ?? o.default) ? "True" : "False"; }
        else if (o.type === "enum") { input = el("select"); for (const c of o.choices) { const op = el("option", c); op.value = c; input.append(op); } input.value = cur ?? o.default; }
        else { input = el("input"); input.value = o.type === "secret" ? "" : (cur ?? ""); if (o.type === "float" || o.type === "int") { input.inputMode = "decimal"; input.value = cur != null ? String(parseFloat(cur)) : ""; } if (o.type === "secret") { input.type = "password"; input.placeholder = game.secretsSet[o.key] ? "Set (type to change; a space removes it)" : "Not set"; input.autocomplete = "new-password"; } }
        input.id = id; input.dataset.key = o.key; input.dataset.orig = input.value; input.disabled = !!o.locked;
        input.addEventListener("input", () => input.classList.toggle("changed", input.value !== input.dataset.orig));
        input.addEventListener("change", () => input.classList.toggle("changed", input.value !== input.dataset.orig));
        const def = o.default ? ` Default: ${o.type === "float" ? parseFloat(o.default) : o.type === "bool" ? (/true/i.test(o.default) ? "on" : "off") : o.default}.` : "";
        const lim = o.max ? ` Range ${o.min} to ${o.max}.` : "";
        card.append(lab, input, el("p", o.help + def + lim + (o.locked ? " (Not editable here.)" : ""), "note"));
      }
      box.append(card);
    }
    const np = Object.keys(game.pending || {}).length;
    $("g-sub").textContent = np ? `${np} change${np === 1 ? " is" : "s are"} waiting: Palworld rewrites its settings when it stops, so Warden writes them at the next stop (the nightly routine, or a restart from here).` : "Changes are written while the server is stopped (Palworld rewrites its settings when it shuts down). Every change keeps a copy of the old file.";
    const pr = $("g-presets"); pr.replaceChildren();
    for (const p of game.presets || []) {
      const b = el("button", null, "preset"); b.type = "button"; b.append(el("strong", p.name), el("span", p.about, "note"));
      b.onclick = () => fillGame(p.values, p.name);
      pr.append(b);
    }
    loadEngine();
    const ne = game.notInEffect || [], fp = game.fileProblems || [];
    $("g-effect").hidden = !ne.length && !game.worldOption && !fp.length;
    $("g-effect-text").textContent = game.worldOption
      ? (game.worldOptionQueued ? "WorldOption.sav will be set aside at the next restart (kept beside the world, so it can be put back); then this file applies." : "The running world has its own WorldOption.sav (it comes with a world uploaded from co-op). The game uses it instead of this file for almost every setting, so changes here don't take effect. Setting it aside makes this file apply; it's kept beside the world, so it can be put back.")
      : "The running server reports different values from this file, usually because it hasn't restarted since the file changed.";
    const ul = $("g-effect-list"); ul.replaceChildren();
    for (const p of fp) ul.append(el("li", "In the file: " + p));
    for (const x of ne.slice(0, 12)) ul.append(el("li", `${x.label}: file ${x.file}, running ${x.running}`));
    if (fp.length && !game.worldOption) $("g-effect-text").textContent = "PalWorldSettings.ini has problems. When the game can't read it, it quietly runs with its defaults:";
    $("g-wo").hidden = !game.worldOption || game.worldOptionQueued || me.role !== "owner";
    $("g-unknown-card").hidden = !game.unknown.length; $("g-unknown").textContent = game.unknown.join(", ");
  } catch (e) { toast(e.message); }
}
function fillGame(values, from) {
  let n = 0, skipped = 0;
  for (const [k, v] of Object.entries(values)) {
    const i = document.querySelector(`#g-groups [data-key="${CSS.escape(k)}"]`);
    if (!i || i.disabled || i.type === "password") { skipped++; continue; }
    const val = i.tagName === "SELECT" ? (/^true$/i.test(v) ? "True" : /^false$/i.test(v) ? "False" : String(v)) : (i.inputMode === "decimal" && !isNaN(parseFloat(v)) ? String(parseFloat(v)) : String(v).replace(/^"|"$/g, ""));
    if (i.value !== val) { i.value = val; i.classList.toggle("changed", i.value !== i.dataset.orig); n++; }
  }
  toast(`${from}: ${n} value${n === 1 ? "" : "s"} filled in${skipped ? ` (${skipped} skipped)` : ""}. Review changes to apply.`);
}
// OptionSettings=(A=1,B="x, y",...) → {A: "1", B: "x, y"}
function parseIni(text) {
  const m = text.match(/OptionSettings=\(([\s\S]*)\)/); if (!m) return null;
  const out = {}; let key = "", val = "", inKey = true, q = false, depth = 0;
  const flush = () => { if (key.trim()) out[key.trim()] = val.trim(); key = ""; val = ""; inKey = true; };
  for (const ch of m[1]) {
    if (inKey) { if (ch === "=") inKey = false; else if (ch !== ",") key += ch; continue; }
    if (ch === '"') q = !q;
    if (!q && ch === "(") depth++;
    if (!q && ch === ")") depth--;
    if (!q && depth === 0 && ch === ",") { flush(); continue; }
    val += ch;
  }
  flush(); return out;
}
$("g-export").addEventListener("click", () => {
  if (!game) return;
  const out = {};
  for (const o of game.catalog) if (o.type !== "secret" && !o.locked && game.values[o.key] != null) out[o.key] = game.values[o.key];
  const a = el("a"); a.href = URL.createObjectURL(new Blob([JSON.stringify({ palworldSettings: out }, null, 2)], { type: "application/json" }));
  a.download = "palworld-settings.json"; a.click(); setTimeout(() => URL.revokeObjectURL(a.href), 1000);
});
document.querySelector('label[for="g-import"]').addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); $("g-import").click(); } });
$("g-import").addEventListener("change", async (e) => {
  const f = e.target.files[0]; e.target.value = ""; if (!f) return;
  if (f.size > 1 << 20) { toast("That file is too big to be a settings file."); return; }
  const text = await f.text(); let values = null;
  try { const j = JSON.parse(text); values = j.palworldSettings || j; } catch (_) { values = parseIni(text); }
  if (!values || typeof values !== "object") { toast("That isn't a settings file Warden understands (JSON from here, or PalWorldSettings.ini)."); return; }
  fillGame(values, f.name);
});
function gameEdits() {
  const out = {};
  for (const i of document.querySelectorAll("#g-groups [data-key]")) {
    if (i.value === i.dataset.orig) continue;
    out[i.dataset.key] = i.type === "password" && i.value.trim() === "" ? "" : i.value;
  }
  return out;
}
async function loadEngine() {
  try {
    const e = await api("/api/engine");
    $("g-engine").value = e.waiting ? e.pending : e.text;
    $("g-engine-state").textContent = e.waiting ? "Changes are waiting for the next stop." : `From ${e.path}${e.text ? "" : " (doesn't exist yet)"}.`;
  } catch (err) { $("g-engine-state").textContent = err.message; }
}
$("g-engine-save").addEventListener("click", async () => {
  try { await api("/api/engine", { text: $("g-engine").value }); toast("Saved. Warden writes it at the next stop."); loadEngine(); } catch (e) { toast(e.message); }
});
for (const b of document.querySelectorAll("[data-arg]")) b.addEventListener("click", () => {
  const box = $("s-c-args"), have = box.value.split(" ").filter(Boolean);
  for (const a of b.dataset.arg.split(" ")) if (!have.some((h) => h.split("=")[0].toLowerCase() === a.split("=")[0].toLowerCase())) have.push(a);
  box.value = have.join(" ");
});
$("g-review").addEventListener("click", async () => {
  const values = gameEdits();
  if (!Object.keys(values).length) { toast("Nothing has changed."); return; }
  let plan;
  try { plan = await api("/api/game-settings/plan", { values }); } catch (e) { toast(e.message); return; }
  if (!plan.changes.length) { toast("Those values are the same as now."); return; }
  const list = plan.changes.map((c) => `${c.label}: ${c.old || "(empty)"} → ${c.new || "(empty)"}`).join("\n");
  const ans = await ask({ title: `Apply ${plan.changes.length} change${plan.changes.length === 1 ? "" : "s"}?`, text: list + "\n\nType LATER to apply them at the next restart, or NOW to restart the server in 1 minute (players are warned).", label: "LATER or NOW" });
  if (ans == null) return;
  const w = ans.trim().toUpperCase();
  if (w !== "LATER" && w !== "NOW") { toast("Not confirmed; nothing was changed."); return; }
  try { await api("/api/game-settings/apply", { values, restart: w === "NOW" ? "now" : "later" }); toast(w === "NOW" ? "Saved. The server restarts in 1 minute and starts with them." : "Saved. Warden writes them at the next stop."); loadGame(); } catch (e) { toast(e.message); }
});

// ---- mods
const KIND = { pak: "PAK mod", ue4ss: "UE4SS Lua mod", palschema: "PalSchema mod", plugin: "Server plugin" };
async function loadMods() {
  try {
    const r = await api("/api/mods"), rows = $("modrows"); rows.replaceChildren();
    const pending = r.mods.filter((m) => m.pending).length;
    $("md-apply").hidden = !(pending && r.running);
    $("md-sub").textContent = r.running ? (pending ? `${pending} change${pending === 1 ? "" : "s"} waiting: they apply at the next nightly run, or now with a restart.` : "Changes wait for the next nightly stop (mod files are locked while the server runs).") : "The server is stopped: changes apply straight away.";
    const pb = $("md-problems"); pb.replaceChildren();
    for (const p of r.problems) pb.append(el("p", `${p.mod} ${p.text}.`, "problem"));
    if (!r.mods.length) { const tr = el("tr"); const td = el("td", "No mods found.", "empty"); td.colSpan = 6; tr.append(td); rows.append(tr); }
    for (const m of r.mods) {
      const tr = el("tr"), acts = el("td", null, "acts");
      const goingOn = m.pending ? m.pending === "enable" : m.enabled;
      const b = el("button", goingOn ? "Turn off" : "Turn on", goingOn ? "small warn" : "small");
      b.onclick = async () => { try { const x = await api("/api/mods/toggle", { id: m.id, op: goingOn ? "disable" : "enable" }); toast(x.applied ? "Done." : "Queued."); loadMods(); } catch (e) { toast(e.message); } };
      acts.append(b);
      const state = m.pending ? `${m.enabled ? "On" : "Off"} → ${m.pending === "enable" ? "on" : "off"}` : (m.enabled ? "On" : "Off");
      tr.append(el("td", m.name, "strong"), el("td", KIND[m.kind] || m.kind), el("td", size(m.size), "num"), el("td", m.changed ? new Date(m.changed).toLocaleDateString() : "–"), el("td", state, m.pending ? "strong" : ""), acts);
      rows.append(tr);
    }
  } catch (e) {}
}
$("md-upload").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = $("md-file").files[0]; if (!f) return;
  const fd = new FormData(); fd.append("file", f);
  toast("Uploading…");
  try {
    const r = await fetch(at("/api/mods/install"), { method: "POST", headers: { "X-CSRF": csrf }, body: fd });
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || `Warden answered ${r.status}`);
    toast(d.applied ? `Installed ${d.id}.` : `${d.id} is ready: it goes in at the next nightly stop, or now with "Apply now".`);
    $("md-file").value = ""; loadMods();
  } catch (err) { toast(err.message); }
});
$("md-apply").addEventListener("click", async () => {
  const ok = await ask({ title: "Apply the mod changes now?", text: "Players get a minute's warning, the server stops, the mods change, and it starts again.", label: "Type APPLY to confirm", confirmWord: "APPLY", ok: "Apply" });
  if (ok == null) return;
  try { await api("/api/mods/apply-now", {}); toast("Restarting in 1 minute to change mods."); setTimeout(loadMods, 90000); } catch (e) { toast(e.message); }
});

// ---- logs
async function loadLogs(first) {
  const sel = $("lg-src");
  try {
    if (first || !sel.options.length) {
      const r = await api("/api/logs"); const cur = sel.value; sel.replaceChildren();
      for (const s of r.sources) { const o = el("option", s.label); o.value = s.id; sel.append(o); }
      if (cur) sel.value = cur;
      if (!r.sources.length) { $("lg-out").textContent = "No logs found yet."; return; }
    }
    const q = $("lg-q").value.trim();
    const r = await api(`/api/logs?source=${encodeURIComponent(sel.value)}&lines=400&q=${encodeURIComponent(q)}`);
    const out = $("lg-out"), atEnd = out.scrollTop + out.clientHeight >= out.scrollHeight - 30;
    out.textContent = r.lines.length ? r.lines.join("\n") : (q ? "No lines match." : "The log is empty.");
    if (atEnd || first) out.scrollTop = out.scrollHeight;
  } catch (e) {}
}
$("lg-src").addEventListener("change", () => loadLogs(false));
let lgT; $("lg-q").addEventListener("input", () => { clearTimeout(lgT); lgT = setTimeout(() => loadLogs(false), 300); });
setInterval(() => { if (!$("view-logs").hidden && $("lg-follow").checked) loadLogs(false); }, 5000);

// ---- Warden's own settings (owner)
let cfg = null;
const lines = (t) => t.split("\n").map((x) => x.trim()).filter(Boolean);
function showMode() { const ext = $("s-c-mode").value === "external"; $("s-ext").hidden = !ext; $("s-sup").hidden = ext; }
$("s-c-mode").addEventListener("change", showMode);
async function loadSettings() {
  try {
    const r = await api("/api/settings"); cfg = r.settings;
    const ds = $("s-d-state"); ds.hidden = !r.discordBot; ds.textContent = r.discordBot ? "Discord bot: " + r.discordBot : "";
    $("set-path").textContent = `Saved in ${r.path}. The server folder is ${cfg.serverDir}.`;
    $("set-error").hidden = !r.error; $("set-error").textContent = r.error ? `Needs attention: ${r.error}` : "";
    $("s-n-on").checked = cfg.nightly.enabled; $("s-n-time").value = cfg.nightly.time; $("s-n-warn").value = (cfg.nightly.warnMinutes || []).join(", ");
    drawPlaces();
    $("s-b-dir").value = cfg.backups.dir; $("s-b-off").value = (cfg.backups.offsite || []).join("\n"); $("s-b-img").value = cfg.backups.image;
    $("s-b-d").value = cfg.backups.keepDaily; $("s-b-w").value = cfg.backups.keepWeekly;
    $("s-u-on").checked = cfg.update.enabled; $("s-u-path").value = cfg.update.steamcmd; $("s-u-val").checked = cfg.update.validate; $("s-u-hold").checked = !!cfg.update.holdForMods; $("s-u-soon").checked = !!cfg.update.soon;
    $("s-c-mode").value = cfg.control.mode; $("s-c-exe").value = cfg.control.exe; $("s-c-args").value = (cfg.control.args || []).join(" ");
    $("s-c-aff").value = cfg.control.affinity; $("s-c-start").value = (cfg.control.startCommand || []).join("\n"); $("s-c-stop").value = cfg.control.stopMarker;
    $("s-ev").value = cfg.events || "";
    const hl = cfg.health || {};
    $("s-h-frozen").value = hl.restartFrozenMinutes ?? 5; $("s-h-mem").value = hl.memoryLimitGB || 0; $("s-h-pause").value = hl.pauseEmptyMinutes || 0;
    const nd = cfg.newsToDiscord || {}; $("s-nd-on").checked = !!nd.on; $("s-nd-feed").value = nd.feed || ""; $("s-nd-hook").value = nd.webhook || ""; $("s-nd-ping").value = nd.mention || "";
    const sp = cfg.statusPage || {}; $("s-p-on").checked = !!sp.on; $("s-p-names").checked = !!sp.showNames; $("s-p-inv").value = sp.invite || ""; $("s-p-addr").value = sp.address || ""; $("s-p-rules").value = sp.rules || "";
    const al = cfg.allowList || {}; $("s-a-on").checked = !!al.on; $("s-a-msg").value = al.message || "";
    const b = cfg.broadcasts || {};
    $("s-m-on").checked = !!b.enabled; $("s-m-list").value = (b.messages || []).join("\n"); $("s-m-every").value = b.everyMinutes || ""; $("s-m-welcome").value = b.welcome || "";
    const n = cfg.notify || {};
    $("s-x-dc").value = n.discordWebhook || ""; $("s-x-ntfy").value = n.ntfyUrl || ""; $("s-x-tok").value = n.ntfyToken || ""; $("s-x-ok").checked = !!n.routineOk; $("s-x-joins").checked = !!n.joins; $("s-x-live").checked = !!n.liveStatus; $("s-x-swh").value = n.statusWebhook || "";
    const db = cfg.discordBot || {};
    $("s-d-tok").value = db.token || ""; $("s-d-guild").value = db.guild || ""; $("s-d-mod").value = (db.modRoles || []).join("\n"); $("s-d-adm").value = (db.adminRoles || []).join("\n"); $("s-d-chan").value = db.channel || ""; $("s-d-chat").value = db.chatChannel || "";
    showMode();
  } catch (e) {}
}
const notifyForm = () => ({ discordWebhook: $("s-x-dc").value.trim(), ntfyUrl: $("s-x-ntfy").value.trim(), ntfyToken: $("s-x-tok").value.trim(), routineOk: $("s-x-ok").checked, joins: $("s-x-joins").checked, liveStatus: $("s-x-live").checked, statusWebhook: $("s-x-swh").value.trim() });
$("s-x-test").addEventListener("click", async () => { try { await api("/api/notify/test", notifyForm()); toast("Test sent."); } catch (e) { toast(e.message); } });
$("setform").addEventListener("submit", async (e) => {
  e.preventDefault();
  const c = structuredClone(cfg);
  c.nightly = { enabled: $("s-n-on").checked, time: $("s-n-time").value.trim(), warnMinutes: $("s-n-warn").value.split(",").map((x) => parseInt(x, 10)).filter((x) => !isNaN(x)) };
  Object.assign(c.backups, { dir: $("s-b-dir").value.trim(), offsite: lines($("s-b-off").value), image: $("s-b-img").value, keepDaily: +$("s-b-d").value, keepWeekly: +$("s-b-w").value });
  Object.assign(c.update, { enabled: $("s-u-on").checked, steamcmd: $("s-u-path").value.trim(), validate: $("s-u-val").checked, holdForMods: $("s-u-hold").checked, soon: $("s-u-soon").checked });
  c.notify = notifyForm();
  c.discordBot = { token: $("s-d-tok").value.trim(), guild: $("s-d-guild").value.trim(), modRoles: lines($("s-d-mod").value), adminRoles: lines($("s-d-adm").value), channel: $("s-d-chan").value.trim(), chatChannel: $("s-d-chat").value.trim() };
  c.events = $("s-ev").value;
  c.health = { restartFrozenMinutes: parseInt($("s-h-frozen").value, 10) || 0, memoryLimitGB: parseFloat($("s-h-mem").value) || 0, pauseEmptyMinutes: parseInt($("s-h-pause").value, 10) || 0 };
  c.newsToDiscord = { on: $("s-nd-on").checked, feed: $("s-nd-feed").value.trim(), webhook: $("s-nd-hook").value.trim(), mention: $("s-nd-ping").value.trim() };
  c.statusPage = { on: $("s-p-on").checked, showNames: $("s-p-names").checked, invite: $("s-p-inv").value.trim(), address: $("s-p-addr").value.trim().slice(0, 100), rules: $("s-p-rules").value.slice(0, 3000) };
  c.allowList = { on: $("s-a-on").checked, message: $("s-a-msg").value.trim() };
  c.broadcasts = { enabled: $("s-m-on").checked, messages: lines($("s-m-list").value), everyMinutes: parseInt($("s-m-every").value, 10) || 0, welcome: $("s-m-welcome").value.trim() };
  Object.assign(c.control, { mode: $("s-c-mode").value, exe: $("s-c-exe").value.trim(), args: $("s-c-args").value.split(" ").filter(Boolean), affinity: $("s-c-aff").value.trim(), startCommand: lines($("s-c-start").value), stopMarker: $("s-c-stop").value.trim() });
  try {
    await api("/api/settings", c); $("set-msg").textContent = "";
    toast("Saved. Warden is restarting; this page comes back in a few seconds.");
    setTimeout(() => location.reload(), 4000);
  } catch (err) { $("set-msg").textContent = err.message; }
});

// ---- files (owner only)
const fs = { root: "", path: "", open: null };
const fq = (p) => `root=${encodeURIComponent(fs.root)}&path=${encodeURIComponent(p)}`;
async function loadFiles() {
  try {
    if (!$("f-root").options.length) {
      const roots = await api("/api/files/roots");
      for (const r of roots) { const o = el("option", r.name); o.value = r.id; $("f-root").append(o); }
      if (!roots.length) { $("f-rows").replaceChildren(); toast("None of the folders exist yet on this server."); return; }
      fs.root = roots[0].id;
    }
    const ls = await api(`/api/files/list?${fq(fs.path)}`);
    const crumbs = $("f-crumbs"); crumbs.replaceChildren();
    const parts = fs.path ? fs.path.split("/") : [];
    const go = (p) => { fs.path = p; loadFiles(); };
    const top = el("button", $("f-root").selectedOptions[0]?.textContent || "Top", "small"); top.type = "button"; top.onclick = () => go(""); crumbs.append(top);
    parts.forEach((p, i) => { const b = el("button", p, "small"); b.type = "button"; b.onclick = () => go(parts.slice(0, i + 1).join("/")); crumbs.append(" / ", b); });
    const rows = $("f-rows"); rows.replaceChildren();
    if (!ls.length) { const tr = el("tr"); const td = el("td", "Empty folder.", "empty"); td.colSpan = 4; tr.append(td); rows.append(tr); }
    for (const e of ls) {
      const p = fs.path ? `${fs.path}/${e.name}` : e.name;
      const tr = el("tr"), acts = el("td", null, "acts");
      let name;
      if (e.dir) { name = el("button", e.name + "/", "small"); name.type = "button"; name.onclick = () => go(p); }
      else name = el("span", e.name);
      if (!e.dir && e.editable) { const b = el("button", "Edit", "small"); b.type = "button"; b.onclick = () => openFile(p); acts.append(b); }
      if (!e.dir) { const a = el("a", "Download", "small"); a.href = at(`/api/files/download?${fq(p)}`); a.setAttribute("download", e.name); acts.append(a); }
      const del = el("button", "Delete", "small danger"); del.type = "button"; del.setAttribute("aria-label", `Delete ${e.name}`);
      del.onclick = async () => {
        if (await ask({ title: `Delete ${e.name}?`, text: "It's moved to Warden's bin (in Warden's data folder), so it can be put back by hand.", ok: "Delete" }) == null) return;
        try { await api("/api/files/trash", { root: fs.root, path: p }); toast("Moved to Warden's bin."); loadFiles(); } catch (err) { toast(err.message); }
      };
      acts.append(del);
      const td = el("td"); td.append(name);
      tr.append(td, el("td", e.dir ? "" : size(e.size), "num"), el("td", when(e.modified)), acts);
      rows.append(tr);
    }
  } catch (e) { toast(e.message); }
}
async function openFile(p) {
  try {
    const r = await api(`/api/files/text?${fq(p)}`);
    fs.open = { path: p, modified: r.modified };
    $("f-edit-name").textContent = p; $("f-text").value = r.text; $("f-edit").hidden = false; $("f-edit-note").textContent = "";
    if (/PalWorldSettings\.ini$/i.test(p)) $("f-edit-note").textContent = "Tip: the Game settings page edits this file with explanations, and keeps it valid.";
    const vs = await api(`/api/files/versions?${fq(p)}`), sel = $("f-vers");
    sel.replaceChildren(el("option", vs.length ? "Earlier versions…" : "No earlier versions")); sel.options[0].value = "";
    for (const v of vs) { const o = el("option", v.replace(/^(\d{4})(\d\d)(\d\d)-(\d\d)(\d\d)(\d\d).*/, "$1-$2-$3 $4:$5:$6")); o.value = v; sel.append(o); }
    $("f-edit").scrollIntoView({ block: "start" }); $("f-text").focus({ preventScroll: true });
  } catch (e) { toast(e.message); }
}
$("f-root").addEventListener("change", () => { fs.root = $("f-root").value; fs.path = ""; $("f-edit").hidden = true; loadFiles(); });
$("f-close").addEventListener("click", () => { $("f-edit").hidden = true; fs.open = null; });
$("f-save").addEventListener("click", async () => {
  if (!fs.open) return;
  try {
    await api("/api/files/text", { root: fs.root, path: fs.open.path, text: $("f-text").value, modified: fs.open.modified });
    toast("Saved. The previous version is kept."); await openFile(fs.open.path); loadFiles();
  } catch (e) { $("f-edit-note").textContent = e.message; }
});
$("f-vers").addEventListener("change", async () => {
  const v = $("f-vers").value; if (!v || !fs.open) return;
  try {
    const r = await api(`/api/files/version?${fq(fs.open.path)}&v=${encodeURIComponent(v)}`);
    $("f-text").value = r.text; $("f-edit-note").textContent = "An earlier version is shown. Save to put it back (the current one is kept too).";
  } catch (e) { toast(e.message); }
});
$("f-up").addEventListener("click", () => $("f-file").click());
$("f-file").addEventListener("change", async () => {
  for (const f of $("f-file").files) {
    const p = fs.path ? `${fs.path}/${f.name}` : f.name;
    try {
      const r = await fetch(at(`/api/files/upload?${fq(p)}`), { method: "POST", headers: { "Content-Type": "application/octet-stream", "X-CSRF": csrf }, body: f });
      if (!r.ok) { let m = `Warden answered ${r.status}`; try { m = (await r.json()).error || m; } catch (e) {} throw new Error(m); }
      toast(`Uploaded ${f.name}.`);
    } catch (e) { toast(`${f.name}: ${e.message}`); }
  }
  $("f-file").value = ""; loadFiles();
});

// ---- routing and polling
function route() {
  const v = (location.hash.replace("#/", "") || "dash");
  const vv = v.split("?")[0];
  const view = ["commands", "players", "activity", "admins", "server", "backups", "settings", "logs", "game", "map", "mods", "guilds", "player", "files"].includes(vv) ? vv : "dash";
  for (const s of document.querySelectorAll(".view")) s.hidden = s.id !== `view-${view}`;
  for (const a of document.querySelectorAll(".side a")) a.classList.toggle("on", a.dataset.view === view);
  if (view === "players") loadRoster();
  if (view === "activity") loadAudit();
  if (view === "admins") loadUsers();
  if (view === "server") loadServer();
  if (view === "commands") loadCommands();
  if (view === "dash") loadNews();
  if (view === "backups") loadBackups();
  if (view === "settings") loadSettings();
  if (view === "logs") loadLogs(true);
  if (view === "game") loadGame();
  if (view === "map") drawMap();
  if (view === "mods") loadMods();
  if (view === "guilds") loadGuilds();
  if (view === "files") loadFiles();
  if (view === "player") { const q = new URLSearchParams(v.split("?")[1] || ""); loadPlayer(q.get("id") || "", q.get("uid") || ""); }
}
window.addEventListener("hashchange", route);
async function refresh() {
  try { render(await api("/api/status")); } catch (e) {}
  try { // safety facts first: when was the world last backed up, and when is the next run
    const s = await api("/api/server");
    $("st-backup").hidden = false; $("st-next").hidden = false;
    const lr = s.lastRun;
    const lb = s.lastBackup, pf = s.proof, lbAt = lb ? new Date(lb.when).getTime() / 1000 : 0;
    $("lastbk").textContent = lb ? ago(lbAt) : "Never";
    $("lastbknote").textContent = !lb ? "No backup yet" : lr && !lr.ok ? `The last ${lr.kind} run had problems: see Server` : pf && pf.ok ? `${when2(lb.when)} · restorable (tested ${when2(pf.at)})` : when2(lb.when);
    $("st-backup").classList.toggle("warn", !lb || (lr && !lr.ok) || Date.now() / 1000 - lbAt > 36 * 3600);
    $("nextrun").textContent = s.nextRun ? when2(s.nextRun) : "Off";
    $("nextrunnote").textContent = s.nextRun ? (s.offsite ? "Backups copied to a second place" : "No second place for backups yet") : "Turn it on in Warden settings";
  } catch (e) {}
}

(async function start() {
  try {
    const out = await api("/api/me");
    if (out.user) signedIn(out); else showGate(out.accounts === 0);
  } catch (e) { showGate(false); }
  setInterval(() => { if (me && !$("layout").hidden) refresh(); }, 10000);
  setInterval(() => { if (me && !$("layout").hidden) history(); }, 60000);
})();

// ---- commands: every action in one place
let people = [];
async function loadCommands() {
  for (const f of document.querySelectorAll("#view-commands .admin-only")) f.hidden = me.role === "moderator";
  try {
    const [r, st] = await Promise.all([api("/api/roster").catch(() => []), api("/api/status").catch(() => ({ players: [] }))]);
    const online = new Set((st.players || []).map((p) => p.userId));
    people = r.filter((p) => p.userId).map((p) => ({ name: p.name, userId: p.userId, online: online.has(p.userId) }));
    const dl = $("c-people"); dl.replaceChildren();
    for (const p of people) { const o = el("option"); o.value = p.name; o.label = p.online ? "online" : p.userId; dl.append(o); }
  } catch (e) {}
}
// A typed name becomes that player's ID; anything else is taken as an ID.
function whoOf(id) {
  const v = $(id).value.trim(), p = people.find((x) => x.name === v);
  return p ? { userId: p.userId, name: p.name } : { userId: v, name: "" };
}
function cmd(form, run) {
  $(form).addEventListener("submit", async (e) => { e.preventDefault(); const b = e.submitter; if (b) b.disabled = true; try { await run(); } finally { if (b) b.disabled = false; } });
}
cmd("c-announce", async () => { await doAction("announce", { message: $("c-an-msg").value.trim() }, "Announced."); $("c-an-msg").value = ""; });
cmd("c-msg", async () => { await doAction("message", { ...whoOf("c-msg-who"), message: $("c-msg-text").value.trim() }, "Sent."); $("c-msg-text").value = ""; });
cmd("c-kick", () => doAction("kick", { ...whoOf("c-kick-who"), message: $("c-kick-why").value.trim() }, "Kicked."));
cmd("c-ban", async () => {
  const w = whoOf("c-ban-who");
  if (await ask({ title: `Ban ${w.name || w.userId}?`, text: "They can't join until someone unbans them.", ok: "Ban" }) == null) return;
  await doAction("ban", { ...w, message: $("c-ban-why").value.trim(), ip: $("c-ban-ip").checked }, "Banned.");
});
cmd("c-unban", () => doAction("unban", whoOf("c-unban-who"), "Unbanned."));
cmd("c-give", async () => {
  const w = whoOf("c-give-who"), n = parseInt($("c-give-n").value, 10) || 1, pal = $("c-give-kind").value === "pal";
  try { await api("/api/action/give", { ...w, kind: pal ? "pal" : "item", id: $("c-give-id").value.trim(), count: pal ? 0 : n, level: pal ? n : 0 }); toast("Given."); } catch (e) { toast(e.message); }
});
cmd("c-restart", async () => {
  const m = parseInt($("c-rs-min").value, 10) || 0;
  if (await ask({ title: "Restart the server?", text: m ? `Players are warned ${m} minute${m === 1 ? "" : "s"} ahead; the world is saved first.` : "It restarts now; the world is saved first.", ok: "Restart" }) == null) return;
  try { await api("/api/server/restart", { minutes: m }); toast(m ? `Restarting in ${m} minute${m === 1 ? "" : "s"}.` : "Restarting."); } catch (e) { toast(e.message); }
});
$("c-save").addEventListener("click", () => doAction("save", {}, "World saved."));
$("c-backup").addEventListener("click", async () => { toast("Backing up…"); try { const r = await api("/api/backups/now", {}); toast(`Backed up: ${(r.made || []).join(", ")}`); } catch (e) { toast(e.message); } });

$("upd-check").addEventListener("click", async () => {
  const b = $("upd-check"); b.disabled = true; $("upd-state").textContent = "Asking Steam (takes up to a minute)…";
  try {
    const u = await api("/api/update/check", {});
    const newer = u.latest && u.installed && u.latest !== u.installed;
    $("upd-state").textContent = !newer ? `Up to date (build ${u.installed || "unknown"}).`
      : `Build ${u.latest} is out; this server has ${u.installed}.` + (u.hold ? (u.allowed === u.latest ? " Allowed: it installs in the next nightly routine." : " It's held while mods are on: check your mods support it, then allow it.") : " It installs in the next nightly routine.");
    const a = $("upd-allow"); a.hidden = !(newer && u.hold && u.allowed !== u.latest); a.textContent = `Allow build ${u.latest}`;
    a.onclick = async () => { try { await api("/api/update/allow", { build: u.latest }); toast("Allowed. It installs in the next nightly routine."); a.hidden = true; } catch (e) { toast(e.message); } };
  } catch (e) { $("upd-state").textContent = e.message; } finally { b.disabled = false; }
});

// Several servers on one machine. The ones this Warden runs come from /api/servers (each has its
// own address under this one); servers that still have a separate Warden come from /api/instances.
let servers = [];
async function loadInstances() {
  const sel = $("switcher");
  let old = [];
  try { servers = await api("/api/servers"); } catch (e) { servers = []; }
  try { old = (await api("/api/instances")).filter((x) => !x.self); } catch (e) {}
  drawServers();
  if (servers.length + old.length < 2) { sel.hidden = true; $("servername").hidden = false; return; }
  sel.replaceChildren();
  for (const x of servers) {
    const state = x.error ? "not running" : x.online ? `online, ${x.players} player${x.players === 1 ? "" : "s"}` : "offline";
    const o = el("option", `${x.serverName || x.name || "Main server"}${x.name ? ` (${x.name})` : ""}: ${state}`);
    o.value = x.self ? "" : x.path; o.selected = !!x.self;
    sel.append(o);
  }
  for (const x of old) {
    const o = el("option", (x.serverName || x.name || "Main server") + (x.name ? ` (${x.name})` : "") + (x.url ? "" : ": not shared remotely"));
    o.value = x.url || ""; o.disabled = !x.url;
    sel.append(o);
  }
  sel.hidden = false; $("servername").hidden = true;
  sel.onchange = () => { if (sel.value) location.href = sel.value; };
}
setInterval(() => { if (me && !document.hidden) loadInstances(); }, 60000);

// The list of servers under Warden settings, with "Remove from Warden" for the added ones.
function drawServers() {
  const ul = $("srv-list"); ul.replaceChildren();
  for (const x of servers) {
    const li = el("li"), text = el("span");
    text.append(el("b", x.serverName || x.name || "Main server"), document.createTextNode(x.name ? ` (${x.name})` : " (the first server)"));
    if (x.serverDir) text.append(document.createTextNode(" in "), el("span", x.serverDir, "mono"));
    text.append(document.createTextNode(x.error ? `. Not running in Warden: ${x.error.replace(/^not running: /, "")}.` : x.online ? `. Online, ${x.players} player${x.players === 1 ? "" : "s"}.` : ". Offline."));
    li.append(text);
    if (x.name) {
      const rm = el("button", "Remove from Warden", "small danger"); rm.type = "button";
      rm.onclick = async () => {
        const ok = await ask({ title: `Remove ${x.name} from Warden?`, text: "Warden stops looking after this server: no more backups, nightly routine or crash restarts for it. Nothing is deleted: the game server, its world and Warden's data folder for it (settings, history, backups list) all stay where they are, and adding it again under the same name brings them back. Warden restarts, which takes a few seconds.", ok: "Remove from Warden" });
        if (ok == null) return;
        try {
          const r = await api(`/api/servers/${encodeURIComponent(x.name)}`, null, "DELETE");
          toast(r.message || "Removed from Warden. Its data folder is kept.");
          setTimeout(() => { if (x.self) location.href = "/"; else location.reload(); }, r.restarting ? 4000 : 500);
        } catch (e) { toast(e.message); }
      };
      li.append(rm);
    }
    ul.append(li);
  }
}
$("srv-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const name = $("srv-name").value.trim().toLowerCase(), msg = $("srv-msg");
  msg.textContent = "";
  try {
    const r = await api("/api/servers", { name, serverDir: $("srv-dir").value.trim() });
    $("srv-name").value = ""; $("srv-dir").value = "";
    if (r.error) msg.textContent = r.error;
    else toast(`Added. Its panel is at ${r.path}; pick it from the list at the top of the page.`);
    loadInstances();
  } catch (e) { msg.textContent = e.message; }
});

// Backup places on other machines and in cloud storage (edited in the settings object, saved with Save).
function drawPlaces() {
  const ul = $("s-places"); ul.replaceChildren();
  const all = [...(cfg.backups.sftp || []).map((p, i) => ({ kind: "sftp", i, label: p.url.replace(/\/\/[^@]*@/, "//") })),
               ...(cfg.backups.webdav || []).map((p, i) => ({ kind: "webdav", i, label: p.url })),
               ...(cfg.backups.s3 || []).map((p, i) => ({ kind: "s3", i, label: `${p.endpoint.replace(/^https?:\/\//, "")} / ${p.bucket}/${p.prefix || ""}` }))];
  if (!all.length) { ul.append(el("li", "None yet.", "note")); return; }
  for (const p of all) {
    const li = el("li"); li.append(el("span", ({ s3: "S3: ", sftp: "SFTP: ", webdav: "WebDAV: " })[p.kind] + p.label, "mono"));
    const rm = el("button", "Remove", "small"); rm.type = "button";
    rm.onclick = () => { cfg.backups[p.kind].splice(p.i, 1); drawPlaces(); toast("Removed. Save to keep the change."); };
    li.append(rm); ul.append(li);
  }
}
$("s3-add").addEventListener("click", () => {
  const t = { endpoint: $("s3-ep").value.trim(), region: $("s3-rg").value.trim(), bucket: $("s3-bk").value.trim(), prefix: $("s3-px").value.trim(), accessKey: $("s3-ak").value.trim(), secretKey: $("s3-sk").value };
  if (!t.endpoint || !t.region || !t.bucket || !t.accessKey || !t.secretKey) { toast("Fill in the endpoint, region, bucket and both keys."); return; }
  (cfg.backups.s3 = cfg.backups.s3 || []).push(t);
  for (const id of ["s3-ep", "s3-rg", "s3-bk", "s3-px", "s3-ak", "s3-sk"]) $(id).value = "";
  drawPlaces(); toast("Added. Save to keep it; the next backup goes there too.");
});

// "2 h ago" style times for tiles (the exact time is in the note).
function ago(sec) {
  const d = Math.max(0, Date.now() / 1000 - sec);
  if (d < 90) return "just now";
  if (d < 3600) return `${Math.round(d / 60)} min ago`;
  if (d < 48 * 3600) return `${Math.round(d / 3600)} h ago`;
  return `${Math.round(d / 86400)} days ago`;
}

$("g-wo").addEventListener("click", async () => {
  if (await ask({ title: "Set WorldOption.sav aside?", text: "At the next restart Warden renames it (kept beside the world), so PalWorldSettings.ini applies. Your world itself is untouched.", ok: "Set it aside" }) == null) return;
  try { await api("/api/game-settings/world-option", {}); toast("Done at the next restart (nightly routine, or Restart on the Commands page)."); loadGame(); } catch (e) { toast(e.message); }
});

async function loadNews() {
  try {
    const r = await api("/api/news"); $("newscard").hidden = !r.on || !r.items.length;
    const ul = $("newslist"); ul.replaceChildren();
    for (const it of r.items) {
      const li = el("li"), t = it.url && it.url.startsWith("https://") ? el("a", it.title) : el("span", it.title);
      if (t.tagName === "A") { t.href = it.url; t.target = "_blank"; t.rel = "noopener noreferrer"; }
      li.append(t, el("span", " · " + new Date(it.date).toLocaleDateString([], { month: "short", day: "numeric" }), "note"));
      if (it.patch) li.append(el("span", "update", "tag"));
      ul.append(li);
    }
  } catch (e) {}
}

document.querySelector('label[for="world-import"]').addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); $("world-import").click(); } });
document.querySelector('label[for="world-import"]').addEventListener("click", async (e) => {
  e.preventDefault();
  const ok = await ask({ title: "Bring a world from co-op", text: "1. On the PC that hosted the co-op game, open %LOCALAPPDATA%\\Pal\\Saved\\SaveGames\\<your Steam ID>\\ and zip the world's folder (the one with Level.sav).\n2. Before that, the host should put their items and Pals in a chest: on a dedicated server the host starts a new character (everyone else keeps theirs).\n\nWarden adds it as a new world beside the current one (nothing is replaced), then you can switch to it.", ok: "Choose the .zip" });
  if (ok != null) $("world-import").click();
});
$("world-import").addEventListener("change", async (e) => {
  const f = e.target.files[0]; e.target.value = ""; if (!f) return;
  const fd = new FormData(); fd.append("file", f); toast("Uploading the world…");
  try {
    const r = await fetch(at("/api/worlds/import"), { method: "POST", body: fd, headers: { "X-CSRF": csrf } });
    const d = await r.json(); if (!r.ok) throw new Error(d.error || "the upload failed");
    loadWorlds();
    const sw = await ask({ title: "World added", text: (d.notes || []).map((n) => "• " + n).join("\n") + "\n\nSwitch the server to it now? (The current world is backed up first and kept.)", ok: "Switch to it" });
    if (sw != null) switchWorld(d.id, f.name.replace(/\.zip$/i, ""));
  } catch (err) { toast(err.message); }
});

// Server page sections: one at a time (remembered on this browser).
function showPane(name) {
  for (const b of document.querySelectorAll('#view-server .seg [role="tab"]')) b.setAttribute("aria-selected", String(b.dataset.pane === name));
  for (const c of document.querySelectorAll('#view-server section[data-pane]')) c.classList.toggle("off", c.dataset.pane !== name);
  try { localStorage.setItem("warden.serverPane", name); } catch (e) {}
}
for (const b of document.querySelectorAll('#view-server .seg [role="tab"]')) b.addEventListener("click", () => showPane(b.dataset.pane));
try { const p = localStorage.getItem("warden.serverPane"); showPane(p || "health"); } catch (e) { showPane("health"); }

// Settings: section links at the top, and a save bar that stays in view and says when something changed.
(function () {
  const form = $("setform"), nav = el("nav", null, "chips"); nav.setAttribute("aria-label", "Settings sections");
  form.querySelectorAll("h2").forEach((h, i) => {
    h.id = h.id || "set-" + i;
    const a = el("a", h.textContent); a.href = "#"; a.onclick = (e) => { e.preventDefault(); h.scrollIntoView({ behavior: "smooth", block: "start" }); };
    nav.append(a);
  });
  form.before(nav);
  const bar = form.querySelector('button[type="submit"]').parentElement; bar.classList.add("savebar");
  const note = el("span", "", "note unsaved"); bar.prepend(note);
  const dirty = () => { note.textContent = "Unsaved changes"; };
  form.addEventListener("input", dirty); form.addEventListener("change", dirty);
  form.addEventListener("submit", () => { note.textContent = ""; });
})();

// Phones show each table row as a card; label every value with its column's heading so the card
// still says what's what. Runs whenever a table is (re)drawn.
function labelCells(root) {
  for (const t of root.querySelectorAll ? root.querySelectorAll(".tablewrap table") : []) {
    const heads = [...t.querySelectorAll("thead th")].map((th) => th.textContent.trim());
    for (const tr of t.querySelectorAll("tbody tr")) {
      [...tr.children].forEach((td, i) => { if (i > 0 && heads[i] && !td.classList.contains("acts") && td.colSpan === 1) td.dataset.label = heads[i]; });
    }
  }
}
new MutationObserver((ms) => { for (const m of ms) if (m.target.closest && m.target.closest(".tablewrap")) { labelCells(m.target.closest(".tablewrap")); } }).observe(document.body, { childList: true, subtree: true });
labelCells(document);
// Graphs are drawn at their real width: redraw them when the window changes size.
let resizeTimer = 0;
window.addEventListener("resize", () => { clearTimeout(resizeTimer); resizeTimer = setTimeout(() => { if (!$("view-dash").hidden) history(); }, 250); });

// Menu group headings show only when something under them is visible (roles hide some pages).
function tidyNav() {
  for (const h of document.querySelectorAll(".side .navhead")) {
    let n = h.nextElementSibling, any = false;
    while (n && !n.classList.contains("navhead")) { if (n.tagName === "A" && !n.hidden) any = true; n = n.nextElementSibling; }
    if (h.hidden !== !any) h.hidden = !any; // only on a real change: this function runs on hidden changes
  }
}
new MutationObserver(tidyNav).observe(document.querySelector(".side"), { attributes: true, subtree: true, attributeFilter: ["hidden"] });
tidyNav();
