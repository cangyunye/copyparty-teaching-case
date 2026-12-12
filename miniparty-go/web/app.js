"use strict";
// miniparty 前端 —— 故意保持 vanilla JS 无构建链（copyparty 的前端同样不上打包器，
// 这是它"体积小"的另一半原因：不背 node_modules 的重量）
const $ = (s) => document.querySelector(s);
const here = location.pathname.replace(/[^/]*$/, ""); // 当前目录，带尾斜杠

const UNITS = ["B", "K", "M", "G", "T"];
const hsz = (n) => {
  let i = 0;
  while (n >= 1024 && i < UNITS.length - 1) { n /= 1024; i++; }
  return i ? n.toFixed(1) + UNITS[i] : n + "B";
};
const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));

let PERM = "";

async function boot() {
  let meta;
  try {
    const res = await fetch(here + "?json");
    if (!res.ok) throw res.status;
    meta = await res.json();
  } catch (e) {
    if (e === 401) { location.reload(); return; } // 整页刷新会拿到登录页（Accept: text/html）
    document.querySelector("tbody").innerHTML = `<tr><td colspan=4 class="empty">加载失败 ${e}</td></tr>`;
    return;
  }
  PERM = meta.perm || "";
  crumbs(meta.dir);
  $("#perm").textContent = PERM;
  $("#who").textContent = meta.user || "匿名";
  $("#outbtn").hidden = !meta.user;
  $("#upbtn").hidden = !PERM.includes("w");

  const tb = $("tbody");
  tb.innerHTML = "";
  for (const e of meta.entries) {
    const tr = document.createElement("tr");
    const href = here + encodeURIComponent(e.n) + (e.d ? "/" : "");
    const name = e.d
      ? `<a class="dir" href="${href}">${esc(e.n)}/</a>`
      : `<a href="${href}">${esc(e.n)}</a>`;
    const del = PERM.includes("d")
      ? `<button class="rm" data-n="${encodeURIComponent(e.n)}" title="删除">✕</button>`
      : "";
    tr.innerHTML = `<td>${name}</td><td>${e.d ? "" : hsz(e.sz)}</td><td>${new Date(e.mt * 1000).toLocaleString()}</td><td>${del}</td>`;
    tb.appendChild(tr);
  }
  if (!meta.entries.length) {
    tb.innerHTML = `<tr><td colspan=4 class="empty">空目录 —— 把文件拖进来，或 <code>curl -T 文件 ${location.origin}${here}文件名</code></td></tr>`;
  }
}

function crumbs(dir) {
  const parts = dir.split("/").filter(Boolean);
  let acc = "";
  let html = `<a href="/">🏠</a>`;
  for (const p of parts) {
    acc += "/" + encodeURIComponent(p) + "/";
    html += ` / <a href="${acc}">${esc(p)}</a>`;
  }
  $("#crumbs").innerHTML = html;
}

// XHR 而不是 fetch：只有 XHR 提供上传进度事件
// （copyparty 的 up2k 上传器同理自己管进度，它更进一步做了分块+哈希续传）
function upload(fileList) {
  const files = [...fileList];
  if (!files.length) return;
  let done = 0;
  const total = files.reduce((a, f) => a + f.size, 0);
  $("#progress").style.display = "block";
  for (const f of files) {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", here + encodeURIComponent(f.name));
    xhr.upload.onprogress = (ev) => {
      const pct = (((done + ev.loaded) / total) * 100).toFixed(1) + "%";
      $("#bar").style.width = pct;
      $("#bar").textContent = pct;
    };
    xhr.onload = () => {
      if (xhr.status >= 300) { alert(`上传失败 ${f.name}: HTTP ${xhr.status}`); return; }
      done += f.size;
      if (done >= total) location.reload();
    };
    xhr.onerror = () => alert("网络错误: " + f.name);
    xhr.send(f);
  }
}

$("#upbtn").onclick = () => $("#fileinp").click();
$("#fileinp").onchange = (ev) => upload(ev.target.files);
$("#outbtn").onclick = () => fetch("/logout").then(() => location.reload());

document.ondragover = (ev) => { ev.preventDefault(); $("#dropzone").style.display = "flex"; };
document.ondragleave = (ev) => { if (!ev.relatedTarget) $("#dropzone").style.display = "none"; };
document.ondrop = (ev) => {
  ev.preventDefault();
  $("#dropzone").style.display = "none";
  upload(ev.dataTransfer.files);
};

$("#list").onclick = async (ev) => {
  const b = ev.target.closest("button.rm");
  if (!b) return;
  const name = decodeURIComponent(b.dataset.n);
  if (!confirm("删除 " + name + " ？（目录会连带整个删掉）")) return;
  const res = await fetch(here + b.dataset.n, { method: "DELETE" });
  if (res.ok) boot();
  else alert("删除失败 HTTP " + res.status);
};

boot();
