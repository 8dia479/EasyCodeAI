package serve

import "net/http"

// index serves the single-page UI. It is one file on purpose: the UI has to work when
// the machine serving it has no build tooling at all - which is the normal case, since
// this runs on a phone as often as on a laptop.
func (h *webHandlers) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(uiHTML))
}

const uiHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>EasyCode</title>
<style>
:root{--bg:#0e1116;--panel:#161b22;--line:#262d38;--text:#e6edf3;--dim:#8b949e;--ok:#3fb950;--bad:#f85149;--accent:#58a6ff;--warn:#d29922}
*{box-sizing:border-box}
body{margin:0;font:14px/1.5 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif;background:var(--bg);color:var(--text)}
header{padding:16px 22px;border-bottom:1px solid var(--line);display:flex;align-items:center;gap:14px;flex-wrap:wrap}
h1{font-size:16px;margin:0;font-weight:600;letter-spacing:.3px}
.pill{font-size:11px;padding:2px 8px;border-radius:10px;background:var(--panel);border:1px solid var(--line);color:var(--dim)}
main{padding:20px 22px;display:grid;gap:20px;grid-template-columns:repeat(auto-fit,minmax(380px,1fr));max-width:1500px}
section{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:16px}
h2{font-size:13px;margin:0 0 12px;text-transform:uppercase;letter-spacing:.6px;color:var(--dim);font-weight:600}
table{width:100%;border-collapse:collapse;font-size:13px}
th,td{text-align:left;padding:7px 8px;border-bottom:1px solid var(--line);white-space:nowrap}
th{color:var(--dim);font-weight:500;font-size:11px;text-transform:uppercase;letter-spacing:.4px}
tr:last-child td{border-bottom:none}
tr.active td{background:rgba(88,166,255,.08)}
tr.active td:first-child::before{content:"● ";color:var(--accent)}
.dot{display:inline-block;width:7px;height:7px;border-radius:50%;margin-right:6px}
.on{background:var(--ok)}.off{background:var(--bad)}
input,button{font:inherit;background:#0d1117;color:var(--text);border:1px solid var(--line);border-radius:6px;padding:6px 10px}
input{min-width:0}
button{cursor:pointer;background:#21262d}
button:hover{border-color:var(--accent)}
button.primary{background:var(--accent);color:#0d1117;border-color:var(--accent);font-weight:600}
.row{display:flex;gap:8px;margin-top:10px;flex-wrap:wrap}
.row input{flex:1}
pre{background:#0d1117;border:1px solid var(--line);border-radius:6px;padding:10px;overflow:auto;font-size:12px;margin:10px 0 0;max-height:220px}
.muted{color:var(--dim);font-size:12px}
code{background:#0d1117;padding:1px 5px;border-radius:4px;font-size:12px}
.bad{color:var(--bad)}.good{color:var(--ok)}
</style>
</head>
<body>
<header>
  <h1>EasyCode</h1>
  <span class="pill" id="hostinfo">connecting…</span>
  <span class="pill" id="activepill">no sandbox</span>
</header>

<main>
  <section>
    <h2>Sandboxes · <code>/list</code></h2>
    <table><thead><tr><th>name</th><th>address</th><th>arch</th><th>cpu</th><th>ram</th><th>disk free</th><th>mcp</th></tr></thead>
    <tbody id="sbtable"><tr><td colspan="7" class="muted">loading…</td></tr></tbody></table>
    <div class="row">
      <input id="chost" placeholder="host or IP">
      <input id="cport" placeholder="port" style="max-width:80px" value="22">
      <button class="primary" onclick="connectBox()">Connect</button>
    </div>
    <div class="row">
      <button onclick="discover()">Discover on LAN</button>
      <input id="dport" placeholder="port" style="max-width:80px" value="22">
      <span class="muted">LAN only — remote hosts need an explicit address</span>
    </div>
    <pre id="sbout" hidden></pre>
  </section>

  <section>
    <h2>Serve · <code>/serve</code></h2>
    <p class="muted">Open a listener on this machine so a controller can attach to it.</p>
    <div class="row">
      <input id="sport" placeholder="port" value="8022" style="max-width:110px">
      <button class="primary" onclick="serveSandbox()">Serve sandbox</button>
      <button onclick="serveWeb()">Serve web</button>
    </div>
    <pre id="serveout" hidden></pre>
  </section>

  <section>
    <h2>Run on sandbox</h2>
    <p class="muted">Runs in the active sandbox, or the one you name.</p>
    <div class="row">
      <input id="rname" placeholder="sandbox (blank = active)" style="max-width:200px">
      <input id="rcmd" placeholder="command, e.g. df -h /data; free -m; uname -m">
      <button class="primary" onclick="runCmd()">Run</button>
    </div>
    <pre id="runout" hidden></pre>
  </section>

  <section>
    <h2>MCP servers</h2>
    <table><thead><tr><th>name</th><th>command</th><th>tools</th></tr></thead>
    <tbody id="mcptable"><tr><td colspan="3" class="muted">loading…</td></tr></tbody></table>
    <div class="row">
      <input id="mname" placeholder="name">
      <input id="mcmd" placeholder="command">
      <button onclick="registerMCP()">Register</button>
    </div>
    <pre id="mcpout" hidden></pre>
  </section>

  <section>
    <h2>Skills</h2>
    <table><thead><tr><th>name</th><th>scope</th><th>description</th></tr></thead>
    <tbody id="skilltable"><tr><td colspan="3" class="muted">loading…</td></tr></tbody></table>
    <p class="muted">Skills live in <code>~/.easycode/skills/&lt;name&gt;/SKILL.md</code></p>
  </section>
</main>

<script>
const $ = s => document.querySelector(s);
function esc(s){return String(s??"").replace(/[&<>"]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]))}
async function j(url, opts){
  const r = await fetch(url, opts);
  const t = await r.text();
  try { return JSON.parse(t) } catch(e){ return {error:t||r.statusText} }
}
function show(sel, obj){ const el=$(sel); el.hidden=false; el.textContent=JSON.stringify(obj,null,1) }

async function loadStatus(){
  const s = await j("/api/status");
  $("#hostinfo").textContent = s.error ? "offline" : (s.host + " - " + s.os + "/" + s.arch + " - " + s.cpus + " cpu");
}

async function loadSandboxes(){
  const d = await j("/api/sandboxes");
  const rows = (d.sandboxes||[]).map(s=>{
    const on = s.reachable;
    const ram = on ? (s.ram_free_mb + " / " + s.ram_total_mb + " MB") : "—";
    const disk = on ? (Number(s.disk_free_gb).toFixed(1) + " GB") : "—";
    return '<tr class="'+(s.name===d.active?'active':'')+'">'
      + '<td><span class="dot '+(on?'on':'off')+'"></span>'+esc(s.name)+'</td>'
      + '<td>'+esc(s.host)+':'+s.port+'</td>'
      + '<td>'+(on?esc(s.arch):'<span class="bad">'+esc(s.error||"unreachable")+'</span>')+'</td>'
      + '<td>'+(on?s.cpus:'—')+'</td><td>'+ram+'</td><td>'+disk+'</td>'
      + '<td>'+(on?(s.mcp?s.mcp.length:0):'—')+'</td></tr>';
  }).join("");
  $("#sbtable").innerHTML = rows || '<tr><td colspan="7" class="muted">none yet — connect one below</td></tr>';
  $("#activepill").textContent = d.active ? "active: "+d.active : "no sandbox";
}

async function connectBox(){
  const host=$("#chost").value.trim(); if(!host){return}
  const port=parseInt($("#cport").value||"22",10);
  show("#sbout", await j("/api/sandboxes/connect",{method:"POST",headers:{"Content-Type":"application/json"},
    body:JSON.stringify({host,port})}));
  loadSandboxes();
}

async function discover(){
  const port=parseInt($("#dport").value||"22",10);
  const el=$("#sbout"); el.hidden=false; el.textContent="scanning the local network…";
  const d = await j("/api/sandboxes/discover?port="+port);
  if(d.error){ el.textContent=d.error; return }
  if(!d.found || !d.found.length){ el.textContent="no SSH hosts answered on this network"; return }
  el.textContent = d.found.map(f=>f.host+":"+f.port+"  SSH").join("\n");
}

async function serveSandbox(){
  const port=parseInt($("#sport").value||"8022",10);
  show("#serveout", await j("/api/serve/sandbox",{method:"POST",headers:{"Content-Type":"application/json"},
    body:JSON.stringify({port})}));
}
async function runCmd(){
  const name=$("#rname").value.trim(), command=$("#rcmd").value.trim();
  if(!command){return}
  const el=$("#runout"); el.hidden=false; el.textContent="running…";
  const d = await j("/api/run",{method:"POST",headers:{"Content-Type":"application/json"},
    body:JSON.stringify({name,command})});
  el.textContent = d.error ? ("error: "+d.error)
    : ("["+d.sandbox+" exit "+d.exit_code+"]\n"+d.stdout);
}

function serveWeb(){ show("#serveout",{info:"the web UI is already the server you are talking to"}) }

async function loadMCP(){
  const d = await j("/api/mcp");
  const toolsBy = {};
  (d.tools||[]).forEach(t=>{ (toolsBy[t.server]=toolsBy[t.server]||[]).push(t.name) });
  const rows = (d.servers||[]).map(s=>'<tr><td>'+esc(s.name)+'</td><td>'+esc(s.command+' '+(s.args||[]).join(" "))+
    '</td><td class="muted">'+esc((toolsBy[s.name]||[]).join(", ")||"—")+'</td></tr>').join("");
  $("#mcptable").innerHTML = rows || '<tr><td colspan="3" class="muted">none registered</td></tr>';
}

async function registerMCP(){
  const name=$("#mname").value.trim(), command=$("#mcmd").value.trim();
  if(!name||!command){return}
  show("#mcpout", await j("/api/mcp/register",{method:"POST",headers:{"Content-Type":"application/json"},
    body:JSON.stringify({name,command,args:[]})}));
  loadMCP();
}

async function loadSkills(){
  const d = await j("/api/skills");
  const rows = (d.skills||[]).map(s=>'<tr><td>'+esc(s.name)+'</td><td class="muted">'+esc(s.scope)+
    '</td><td class="muted">'+esc(s.description)+'</td></tr>').join("");
  $("#skilltable").innerHTML = rows || '<tr><td colspan="3" class="muted">no skills — run <code>easycode skill init</code></td></tr>';
}

loadStatus(); loadSandboxes(); loadMCP(); loadSkills();
setInterval(loadSandboxes, 15000);
</script>
</body>
</html>
`
