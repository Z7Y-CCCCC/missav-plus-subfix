package main

const dashboardHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>MissAV 高速下载管理 · 本地多连接队列</title>
<style>
  :root {
    --bg: #0c0e13; --card: #151923; --card-hover: #1a1f2c; --border: #262d3d;
    --text: #edf1f7; --muted: #8b95a8; --accent: #3b82f6; --green: #22c55e;
    --amber: #f59e0b; --red: #ef4444;
  }
  * { box-sizing: border-box; }
  body { margin: 0; font-family: "Microsoft YaHei", system-ui, -apple-system, sans-serif; background: var(--bg); color: var(--text); }
  .wrap { max-width: 980px; margin: 0 auto; padding: 24px 18px 60px; }
  header { display: flex; justify-content: space-between; align-items: center; gap: 14px; flex-wrap: wrap; margin-bottom: 18px; }
  h1 { margin: 0; font-size: 20px; display: flex; align-items: center; gap: 10px; }
  .badge { font-size: 12px; font-weight: 500; padding: 3px 10px; border-radius: 999px; background: rgba(34,197,94,.14); color: #4ade80; border: 1px solid rgba(34,197,94,.3); }
  .card { background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 16px; margin-bottom: 14px; }
  .cfg-grid { display: grid; grid-template-columns: 2fr 1fr 1.3fr 1.3fr; gap: 10px; align-items: end; }
  @media (max-width: 780px) { .cfg-grid { grid-template-columns: 1fr 1fr; } }
  label { display: block; font-size: 12px; color: var(--muted); margin-bottom: 5px; }
  input, select { width: 100%; background: #0f131b; color: var(--text); border: 1px solid var(--border); border-radius: 8px; padding: 8px 10px; font-size: 13px; }
  .btn { cursor: pointer; border: 1px solid var(--border); background: #1d2433; color: var(--text); border-radius: 8px; padding: 7px 12px; font-size: 13px; transition: .15s; }
  .btn:hover { background: #263044; }
  .btn-primary { background: var(--accent); border-color: var(--accent); color: #fff; font-weight: 600; }
  .btn-primary:hover { filter: brightness(1.1); }
  .btn-danger { color: #fca5a5; border-color: rgba(239,68,68,.35); background: rgba(239,68,68,.12); }
  .task { background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 14px 16px; margin-bottom: 12px; }
  .task-top { display: flex; justify-content: space-between; align-items: center; gap: 12px; flex-wrap: wrap; }
  .task-title { font-size: 15px; font-weight: 700; display: flex; align-items: center; gap: 8px; }
  .pill { font-size: 11px; padding: 2px 7px; border-radius: 6px; background: #232b3b; color: #cbd5e1; font-weight: 500; }
  .pill-sub { background: rgba(59,130,246,.16); color: #93c5fd; }
  .pill-done { background: rgba(34,197,94,.16); color: #4ade80; }
  .pill-err { background: rgba(239,68,68,.16); color: #f87171; }
  .meta { font-size: 12px; color: var(--muted); }
  .bar-bg { height: 8px; border-radius: 999px; background: #0d1017; overflow: hidden; margin: 10px 0 8px; border: 1px solid #1f2636; }
  .bar-fill { height: 100%; background: linear-gradient(90deg, #3b82f6, #22c55e); transition: width .25s ease; }
  .task-bottom { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; }
  .actions { display: flex; gap: 8px; flex-wrap: wrap; }
  .empty { text-align: center; padding: 48px 16px; color: var(--muted); }
  .tip { font-size: 12px; color: var(--muted); margin-top: 8px; }
</style>
</head>
<body>
<div class="wrap">
  <header>
    <h1>⚡ MissAV 高速下载队列 <span id="healthBadge" class="badge">引擎运行中</span></h1>
    <div class="actions">
      <button class="btn" onclick="openDownloadDir()">📂 打开下载文件夹</button>
      <button class="btn" onclick="loadAll()">刷新</button>
    </div>
  </header>

  <div class="card">
    <div class="cfg-grid">
      <div>
        <label>保存文件夹</label>
        <input id="cfgDir" type="text" placeholder="C:\Users\...\Downloads\MissAV">
      </div>
      <div>
        <label>独立 TCP 线程数 (4~64)</label>
        <input id="cfgConc" type="number" min="4" max="64" value="24">
      </div>
      <div>
        <label>网络通道（解决晚高峰限速）</label>
        <select id="cfgProxy" onchange="toggleCustomProxy()">
          <option value="system">自动跟随系统代理 (Clash)</option>
          <option value="direct">强制直连 (绕过代理)</option>
          <option value="custom">自定义代理地址</option>
        </select>
      </div>
      <div>
        <label>默认字幕焊入方式</label>
        <select id="cfgSubMode">
          <option value="mkv">MKV 无损内封字幕（2秒·推荐）</option>
          <option value="mp4_soft">MP4 软封字幕（2秒·手机兼容）</option>
          <option value="mp4_burn">MP4 硬烧焊死字幕（全平台直显）</option>
          <option value="ts_srt">仅合并 TS + 同名 SRT</option>
        </select>
      </div>
    </div>
    <div id="customProxyRow" style="display:none;margin-top:10px;max-width:340px;">
      <label>自定义代理地址</label>
      <input id="cfgCustomProxy" type="text" placeholder="http://127.0.0.1:7890">
    </div>
    <div style="display:flex;justify-content:space-between;align-items:center;margin-top:12px;flex-wrap:wrap;gap:8px;">
      <div class="tip" id="sysHint">提示：网页上点「高速队列下载」后可随时关闭浏览器标签页，任务将在本程序后台满速完成并自动封装字幕。</div>
      <button class="btn btn-primary" onclick="saveConfig()">保存设置</button>
    </div>
  </div>

  <div id="taskList"></div>
</div>
<script>
const subModeLabels = { mkv: "MKV无损内封", mp4_soft: "MP4软封字幕", mp4_burn: "MP4硬烧焊死", ts_srt: "TS+同名SRT" };
function fmtMB(b) { return (Number(b || 0) / 1048576).toFixed(1) + " MB"; }
function fmtETA(sec) {
  sec = Math.max(0, Math.round(sec || 0));
  if (!sec) return "";
  const m = Math.floor(sec / 60), s = sec % 60;
  return m > 0 ? (" · 剩余 " + m + "分" + s + "秒") : (" · 剩余 " + s + "秒");
}
function esc(s) {
  return String(s || "").replace(/[&<>"']/g, c => ({ "&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;" }[c]));
}
function toggleCustomProxy() {
  document.getElementById("customProxyRow").style.display =
    document.getElementById("cfgProxy").value === "custom" ? "block" : "none";
}
async function loadConfig() {
  const [hRes, cRes] = await Promise.all([fetch("/api/health"), fetch("/api/config")]);
  const health = await hRes.json();
  const cfg = await cRes.json();
  document.getElementById("healthBadge").textContent =
    (health.ffmpeg ? "FFmpeg就绪 · " : "未检测到FFmpeg · ") + (health.proxyDetected || "系统直连");
  document.getElementById("cfgDir").value = cfg.downloadDir || "";
  document.getElementById("cfgConc").value = cfg.concurrency || 24;
  document.getElementById("cfgProxy").value = cfg.proxyMode || "system";
  document.getElementById("cfgCustomProxy").value = cfg.customProxy || "http://127.0.0.1:7890";
  document.getElementById("cfgSubMode").value = cfg.defaultSubMode || "mkv";
  toggleCustomProxy();
}
async function saveConfig() {
  const payload = {
    downloadDir: document.getElementById("cfgDir").value.trim(),
    concurrency: Number(document.getElementById("cfgConc").value) || 24,
    proxyMode: document.getElementById("cfgProxy").value,
    customProxy: document.getElementById("cfgCustomProxy").value.trim(),
    defaultSubMode: document.getElementById("cfgSubMode").value
  };
  await fetch("/api/config", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload) });
  await loadConfig();
  alert("设置已保存，新任务立即生效！");
}
async function taskAction(id, action) {
  await fetch("/api/tasks/" + encodeURIComponent(id) + "/" + action, { method: "POST" });
  loadTasks();
}
async function openDownloadDir() {
  await fetch("/api/open-dir", { method: "POST" });
}
async function loadTasks() {
  const res = await fetch("/api/tasks");
  const tasks = await res.json();
  const box = document.getElementById("taskList");
  if (!tasks.length) {
    box.innerHTML = '<div class="card empty">暂无下载任务。打开任意 MissAV 视频页 → 点击工具栏「下载」→ 点击「高速队列下载 + 自动焊字幕」即可开始！</div>';
    return;
  }
  box.innerHTML = tasks.map(t => {
    const statusClass = t.status === "completed" ? "pill-done" : (t.status === "failed" ? "pill-err" : "");
    const segInfo = t.totalSegments ? (t.doneSegments + "/" + t.totalSegments + " 片 · ") : "";
    const speedInfo = t.status === "downloading" ? (" · " + Number(t.speedMBs || 0).toFixed(1) + " MB/s" + fmtETA(t.etaSeconds)) : "";
    const btns = [];
    if (t.status === "downloading" || t.status === "queued") {
      btns.push('<button class="btn" onclick="taskAction(\'' + esc(t.id) + '\',\'pause\')">暂停</button>');
    }
    if (t.status === "paused" || t.status === "failed" || t.status === "cancelled") {
      btns.push('<button class="btn btn-primary" onclick="taskAction(\'' + esc(t.id) + '\',\'resume\')">继续/重试</button>');
    }
    if (t.status === "completed" && t.outputPath) {
      btns.push('<button class="btn btn-primary" onclick="taskAction(\'' + esc(t.id) + '\',\'reveal\')">定位文件</button>');
    }
    btns.push('<button class="btn btn-danger" onclick="taskAction(\'' + esc(t.id) + '\',\'delete\')">删除</button>');
    return '<div class="task">' +
      '<div class="task-top">' +
        '<div class="task-title">' + esc(t.code || t.title || "视频") +
          (t.label ? '<span class="pill">' + esc(t.label) + '</span>' : '') +
          '<span class="pill pill-sub">' + esc(subModeLabels[t.subMode] || t.subMode) + (t.hasSubtitle ? ' · 含字幕' : '') + '</span>' +
          '<span class="pill ' + statusClass + '">' + esc(t.percent.toFixed(1)) + '%</span>' +
        '</div>' +
        '<div class="meta">' + segInfo + fmtMB(t.downloadedBytes) + speedInfo + '</div>' +
      '</div>' +
      '<div class="bar-bg"><div class="bar-fill" style="width:' + Math.min(100, Math.max(0, t.percent || 0)) + '%"></div></div>' +
      '<div class="task-bottom">' +
        '<div class="meta">' + esc(t.statusText || t.status) + (t.outputPath ? (' · ' + esc(t.outputPath)) : '') + '</div>' +
        '<div class="actions">' + btns.join("") + '</div>' +
      '</div>' +
    '</div>';
  }).join("");
}
async function loadAll() { await loadConfig(); await loadTasks(); }
loadAll();
setInterval(loadTasks, 1200);
</script>
</body>
</html>`
