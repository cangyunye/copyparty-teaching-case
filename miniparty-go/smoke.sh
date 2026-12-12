#!/bin/bash
# 端到端冒烟测试：起两个卷（一个匿名全权、一个仅 alice）→ 打一套 curl 组合拳 → 报告
set -e
cd "$(dirname "$0")"
BIN="${MINIPARTY_BIN:-./dist/miniparty}"
[ -x "$BIN" ] || { echo "先运行 ./build.sh"; exit 1; }

TD="$(mktemp -d)"
PORT=$(jot -r 1 20000 40000 2>/dev/null || echo 3977)
P2=$(jot -r 1 40001 50000 2>/dev/null || echo 3978)
P3=$(jot -r 1 50001 60000 2>/dev/null || echo 3979)
echo "hello miniparty" > "$TD/hello.txt"
head -c 1048576 /dev/urandom > "$TD/blob.bin"
mkdir -p "$TD/sub" && echo nested > "$TD/sub/nested.txt"
printf uploaded > "$TD/.upsrc"

"$BIN" -p "$PORT" -v "$TD:files:rwd" -v "$TD:secure:rw:alice" -a alice:wonderland > "$TD/.log" 2>&1 &
SRV=$!
SRV2=""
trap 'kill $SRV $SRV2 2>/dev/null; rm -rf "$TD"' EXIT
for i in $(seq 40); do curl -s -o /dev/null "http://127.0.0.1:$PORT/" && break; sleep 0.1; done

B="http://127.0.0.1:$PORT"
pass=0; fail=0
ck() {
	if [ "$2" = "$3" ]; then echo "  ok   $1"; pass=$((pass+1));
	else echo "  FAIL $1: got [$2] want [$3]"; fail=$((fail+1)); fi
}

body=$(curl -s "$B/")
case "$body" in */files/*) r=ok ;; *) r=bad ;; esac
ck "多卷入口页列出 /files/" "$r" "ok"

code=$(curl -s -o /dev/null -w '%{http_code}' "$B/files")
ck "卷路径补尾斜杠 (302)" "$code" "302"

hdr=$(curl -s -D - -o /dev/null -H 'Accept-Encoding: gzip' "$B/-/style.css" | grep -i '^content-encoding:' | tr -d '\r' | awk '{print $2}')
ck "UI 资源 .gz 直吐 (Content-Encoding: gzip)" "$hdr" "gzip"

html=$(curl -s -H 'Accept-Encoding: identity' "$B/-/index.html" | head -c 15)
ck "非 gzip 客户端现场解压兜底" "${html:0:15}" "<!doctype html>"

n=$(curl -s "$B/files/?json" | grep -o '"n":"hello.txt"' | wc -l | tr -d ' ')
ck "JSON 目录清单" "$n" "1"

ck "下载内容一致" "$(curl -s "$B/files/hello.txt")" "hello miniparty"

code=$(curl -s -o /dev/null -w '%{http_code}' -H 'Range: bytes=0-4' "$B/files/blob.bin")
ck "Range 断点下载 (206)" "$code" "206"

code=$(curl -s -o /dev/null -w '%{http_code}' -T "$TD/.upsrc" "$B/files/up.txt")
ck "PUT 上传 (201)" "$code" "201"
ck "上传落盘一致" "$(cat "$TD/up.txt")" "uploaded"

code=$(curl -s -o /dev/null -w '%{http_code}' -T "$TD/.upsrc" "$B/files/deep/dir/up.txt")
ck "PUT 自动创建父目录 (201)" "$code" "201"

code=$(curl -s -o /dev/null -w '%{http_code}' -T /dev/null "$B/files/empty.bin")
ck "0 字节 PUT (201)" "$code" "201"

code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$B/files/up.txt")
ck "DELETE (204)" "$code" "204"
[ ! -e "$TD/up.txt" ] && d=1 || d=0
ck "删除真实生效" "$d" "1"

code=$(curl -s -o /dev/null -w '%{http_code}' "$B/secure/?json")
ck "受限卷拒绝匿名读 (401)" "$code" "401"

code=$(curl -s -o /dev/null -w '%{http_code}' -T "$TD/.upsrc" "$B/secure/deny.txt")
ck "受限卷拒绝匿名写 (401)" "$code" "401"

code=$(curl -s -o /dev/null -w '%{http_code}' -u alice:wrongpw -T "$TD/.upsrc" "$B/secure/ok.txt")
ck "错误密码 (401)" "$code" "401"

code=$(curl -s -o /dev/null -w '%{http_code}' -u alice:wonderland -T "$TD/.upsrc" "$B/secure/ok.txt")
ck "alice 登录上传 (201)" "$code" "201"

code=$(curl -s -o /dev/null -w '%{http_code}' "$B/nope/file.txt")
ck "未知卷 404" "$code" "404"

code=$(curl -s -o /dev/null -w '%{http_code}' --path-as-is "$B/files/..%2f..%2f..%2fetc%2fpasswd")
case "$code" in 404|403) r=ok ;; *) r=$code ;; esac
ck "路径穿越被 safeJoin 折叠" "$r" "ok"

# ============ 第二组：HTTP API（对照 copyparty devnotes.md 的常用命令）============

ls_t=$(curl -s "$B/files/?ls=t" | grep -cF $'\thello.txt' || true)
ck "?ls=t 纯文本清单" "$ls_t" "1"

ls_n=$(curl -s "$B/files/?ls" | grep -o '"n":"hello.txt"' | wc -l | tr -d ' ')
ck "?ls 兼容别名（JSON）" "$ls_n" "1"

touch "$TD/.secret"
hidden=$(curl -s "$B/files/?ls" | grep -c 'secret' || true)
ck "点文件默认隐藏" "$hidden" "0"
dots=$(curl -s "$B/files/?ls&dots" | grep -c 'secret' || true)
ck "?dots 显示点文件" "$dots" "1"

dl_hdr=$(curl -s -D - -o /dev/null "$B/files/hello.txt?dl" | grep -i '^content-disposition:' | grep -c attachment || true)
ck "裸 ?dl 触发强制下载" "$dl_hdr" "1"

curl -s "$B/files/?tar" -o "$TD/out.tar"
tarn=$(tar -tf "$TD/out.tar" | grep -c 'hello.txt' || true)
ck "?tar 目录打包下载" "$tarn" "1"

curl -s "$B/files/?tar=gz" -o "$TD/out.tgz"
targz=$(tar -tzf "$TD/out.tgz" 2>/dev/null | grep -c 'nested.txt' || true)
ck "?tar=gz gzip 打包下载" "$targz" "1"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/files/?mkdir=newdir")
ck "POST ?mkdir (201)" "$code" "201"
[ -d "$TD/newdir" ] && r=1 || r=0
ck "mkdir 真实生效" "$r" "1"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/files/hello.txt?copy=/newdir/hello2.txt")
ck "POST ?copy (201)" "$code" "201"
ck "copy 内容一致" "$(cat "$TD/newdir/hello2.txt")" "hello miniparty"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/files/newdir/hello2.txt?move=/renamed.txt")
ck "POST ?move 改名 (201)" "$code" "201"
[ -f "$TD/renamed.txt" ] && [ ! -e "$TD/newdir/hello2.txt" ] && r=1 || r=0
ck "move 真实生效" "$r" "1"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/files/renamed.txt?move=/newdir")
ck "POST ?move 移入目录 (201)" "$code" "201"
[ -f "$TD/newdir/renamed.txt" ] && r=1 || r=0
ck "move 落到目标目录内" "$r" "1"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/files/newdir?delete")
ck "POST ?delete 递归删目录 (204)" "$code" "204"
[ ! -e "$TD/newdir" ] && r=1 || r=0
ck "?delete 真实生效" "$r" "1"

# ============ 第三组：断点续传上传（Content-Range 协议）============

UP="$(mktemp -d)"
head -c 3145728 /dev/urandom > "$UP/big.bin"
split -b 1048576 "$UP/big.bin" "$UP/ck_"

ck_head() { curl -s -D - -o /dev/null "$@" | tr -d '\r'; }
off=$(ck_head -X PUT -H 'Content-Range: bytes 0-1048575/3145728' --upload-file "$UP/ck_aa" "$B/files/resume.bin" | grep -i '^x-upload-offset:' | awk '{print $2}')
ck "分块1 上传后 X-Upload-Offset=1048576" "$off" "1048576"

off2=$(ck_head -X PUT -H 'Content-Range: bytes 2097152-3145727/3145728' --upload-file "$UP/ck_ac" "$B/files/resume.bin" | grep -i '^x-upload-offset:' | awk '{print $2}')
codeoff=$(ck_head -X PUT -H 'Content-Range: bytes 2097152-3145727/3145728' --upload-file "$UP/ck_ac" "$B/files/resume.bin" | grep -i '^HTTP' | awk '{print $2}')
ck "乱序块被拒 (409)" "$codeoff" "409"
ck "409 带回正确续传点" "$off2" "1048576"

off3=$(ck_head "$B/files/resume.bin?offset" | grep -i '^x-upload-offset:' | awk '{print $2}')
ck "?offset 查询续传点" "$off3" "1048576"

part_hidden=$(curl -s "$B/files/?ls" | grep -c 'mp-part' || true)
ck "续传暂存不出现在清单" "$part_hidden" "0"

code=$(curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Range: bytes 1048576-2097151/3145728' --upload-file "$UP/ck_ab" "$B/files/resume.bin")
ck "分块2 续传 (200)" "$code" "200"

code=$(curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Range: bytes 2097152-3145727/3145728' --upload-file "$UP/ck_ac" "$B/files/resume.bin")
ck "收尾块转正 (201)" "$code" "201"
cmp -s "$UP/big.bin" "$TD/resume.bin" && r=ok || r=bad
ck "续传结果逐字节一致" "$r" "ok"

# 中断场景模拟：传 1 块 → 放弃会话 → 状态清干净
curl -s -o /dev/null -X PUT -H 'Content-Range: bytes 0-1048575/3145728' --upload-file "$UP/ck_aa" "$B/files/giveup.bin"
code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$B/files/giveup.bin?abort=1")
ck "?abort 放弃续传会话 (204)" "$code" "204"
code=$(curl -s -o /dev/null -w '%{http_code}' "$B/files/giveup.bin?offset")
ck "放弃后 ?offset 404" "$code" "404"

# ?apnd 追加模式
printf 'part1-' > "$TD/apnd.txt"
printf 'part2' > "$TD/apnd2.txt"
curl -s -o /dev/null -T "$TD/apnd.txt" "$B/files/apnd-out.txt"
curl -s -o /dev/null -T "$TD/apnd2.txt" "$B/files/apnd-out.txt?apnd"
ck "?apnd 追加写入" "$(cat "$TD/apnd-out.txt")" "part1-part2"

# ============ 第四组：TLS + 会话鉴权（第二个实例：明文跳转 + https）============

"$BIN" -p "$P2" -s "$P3" -v "$TD:files:rwd" -v "$TD:secure:rw:alice" -a alice:wonderland \
	-cert-cache "$TD/certs" > "$TD/.log2" 2>&1 &
SRV2=$!
B2H="http://127.0.0.1:$P2"
B2S="https://127.0.0.1:$P3"
for i in $(seq 40); do curl -sk -o /dev/null "$B2S/files/?ls=t" && break; sleep 0.1; done

[ -f "$TD/certs/cert.pem" ] && r=1 || r=0
ck "自签证书自动生成并缓存" "$r" "1"

enc=$(curl -sk "$B2S/files/?ls=t" | grep -c hello || true)
ck "https 下正常服务" "$enc" "1"

loc=$(curl -s -D - -o /dev/null "$B2H/files/" | grep -i '^location:' | tr -d '\r')
case "$loc" in *https://127.0.0.1:$P3/files/*) r=ok ;; *) r="$loc" ;; esac
ck "明文端口 302 跳转 https" "$r" "ok"

code=$(curl -sk -o /dev/null -w '%{http_code}' "$B2S/secure/?ls")
ck "TLS 实例受限卷拒绝匿名 (401)" "$code" "401"

code=$(curl -sk -o /dev/null -w '%{http_code}' -d 'user=alice&pass=nope' "$B2S/login")
ck "会话登录错误密码 (401)" "$code" "401"

CJ="$TD/cookies.txt"
code=$(curl -sk -o /dev/null -w '%{http_code}' -c "$CJ" -d 'user=alice&pass=wonderland' "$B2S/login")
ck "会话登录成功 (200)" "$code" "200"
grep -q mps "$CJ" && r=1 || r=0
ck "会话 cookie 已发放" "$r" "1"

sc=$(curl -sk -D - -o /dev/null -d 'user=alice&pass=wonderland' "$B2S/login" | grep -i '^set-cookie' | tr -d '\r')
case "$sc" in *HttpOnly*SameSite=Lax*Secure*|*HttpOnly*Secure*SameSite=Lax*) r=ok ;; *) r="$sc" ;; esac
ck "cookie 带 HttpOnly+SameSite=Lax+Secure" "$r" "ok"

n=$(curl -sk -b "$CJ" "$B2S/secure/?ls=t" | grep -c hello || true)
ck "会话 cookie 访问受限卷" "$n" "1"

code=$(curl -sk -o /dev/null -w '%{http_code}' -b "$CJ" -T "$TD/.upsrc" "$B2S/secure/sess-up.txt")
ck "会话身份上传 (201)" "$code" "201"

code=$(curl -sk -o /dev/null -w '%{http_code}' -H 'Cookie: mps=forged-token' "$B2S/secure/?ls")
ck "伪造 cookie 被拒 (401)" "$code" "401"

login_html=$(curl -sk -H 'Accept: text/html' "$B2S/secure/" | grep -c 'name="user"' || true)
ck "浏览器访问受限卷给登录页" "$login_html" "1"

curl -sk -o /dev/null -b "$CJ" -c "$CJ" "$B2S/logout"
code=$(curl -sk -o /dev/null -w '%{http_code}' -b "$CJ" "$B2S/secure/?ls")
ck "登出后会话失效 (401)" "$code" "401"

code=$(curl -sk -o /dev/null -w '%{http_code}' -u alice:wonderland "$B2S/secure/?ls=t")
ck "Basic Auth 在 TLS 上仍可用" "$code" "200"

echo
echo "通过 $pass / $((pass+fail))"
[ "$fail" = 0 ]
