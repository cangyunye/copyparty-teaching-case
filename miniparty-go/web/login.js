"use strict";
// 登录页：回跳地址优先取 ?back=（错误密码重来的场景），否则取当前路径；
// ?err=1 时显示错误提示
const q = new URLSearchParams(location.search);
document.getElementById("back").value = q.get("back") || location.pathname;
if (q.has("err")) {
  document.getElementById("err").style.display = "block";
}
