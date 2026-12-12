# miniparty HTTP API 参考（curl 速查）

> 参数命名对齐 copyparty 的 `docs/devnotes.md "# http api"`，方便对照与脚本复用。
> 鉴权：会话 cookie（浏览器，一次登录）或 Basic Auth（curl/API），见下方鉴权章节。
> 所有写操作需要对应权限位：`w`=写(上传/建目录)，`d`=删，读一律要 `r`。
>
> 启动示例（`$B = http://127.0.0.1:3929`，`$S = https://127.0.0.1:3930`）：
> ```sh
> # 纯 http：
> ./dist/miniparty -v /nas:files:rwd -p 3929
> # https（自签证书自动生成并缓存）+ 明文端口只做跳转：
> ./dist/miniparty -v /nas:files:rwd -p 3929 -s 3930
> # 正式证书：
> ./dist/miniparty -v /nas:files:rwd -s 3930 -cert /etc/ssl/fullchain.pem -key /etc/ssl/privkey.pem
> ```

## 读取 / 下载

| 方法 | URL | 说明 | curl 示例 |
|---|---|---|---|
| GET | `<文件URL>` | 下载（浏览器内可预览，自动支持 Range） | `curl -o out.bin $B/files/a.bin` |
| GET | `<文件URL>?dl` | 强制下载（带 Content-Disposition；`?dl=1` 同效） | `curl -OJ "$B/files/a.bin?dl"` |
| GET | `<目录URL>?ls` | 目录清单 JSON（与 copyparty 同名参数） | `curl "$B/files/?ls"` |
| GET | `<目录URL>?ls=t` | 纯文本清单（`大小\t名称`） | `curl "$B/files/?ls=t"` |
| GET | `<目录URL>?ls&dots` | 清单含点文件（`.mp-part-*` 永远隐藏） | `curl "$B/files/?ls&dots"` |
| GET | `<目录URL>?json` | 同 `?ls`（本 UI 使用的历史别名） | `curl "$B/files/?json"` |
| GET | `<目录URL>?tar` | 整目录打包成 tar 流式下载 | `curl -o dir.tar "$B/files/?tar"` |
| GET | `<目录URL>?tar=gz` | gzip 压缩的 tar | `curl -o dir.tgz "$B/files/?tar=gz"` |
| GET | `<文件URL>` + `Range` | 断点/分块下载（206，标准 HTTP） | `curl -H 'Range: bytes=104857600-' -o 剩余部分 $B/files/a.bin` |

**断点续传下载**是标准 HTTP Range，任何下载器/浏览器原生支持：

```sh
# 先取大小
TOTAL=$(curl -sI "$B/files/big.bin" | awk '/^[Cc]ontent-[Ll]ength/{print $2}' | tr -d '\r')
# 已下载 104857600 字节后中断 → 从断点继续，追加到同一文件
curl -C 104857600 -o big.bin "$B/files/big.bin"     # curl -C 自动续传，最简写法
curl -C -   -o big.bin "$B/files/big.bin"           # 让 curl 自己推断断点
```

## 上传

| 方法 | URL | 说明 | curl 示例 |
|---|---|---|---|
| PUT | `<目标URL>` | 整文件上传（原子落盘，自动建父目录） | `curl -T a.bin $B/files/a.bin` |
| PUT | `<目标URL>?apnd` | 追加模式（字节接到已有文件尾） | `curl -T part2 $B/files/a.bin?apnd` |
| PUT | + `Content-Range` | **服务端托管断点的分块续传**，协议见下节 | 见下 |
| DELETE | `<URL>?abort=1` | 放弃续传会话（只清暂存，不动成品） | `curl -X DELETE "$B/files/a.bin?abort=1"` |

### 断点续传上传协议（Content-Range 分块）

服务端把分块暂存为同目录下的 `.mp-part-<名称>` 隐藏文件（不出现在任何清单里），
收尾块到达时原子 `rename` 转正——下载方永远不会看到半成品。

```sh
# 假设要传 3MB 的 big.bin，分 3 块，每块 1MB：
split -b 1048576 big.bin /tmp/ck_          # ck_aa / ck_ab / ck_ac

# 块 1（起点必须为 0，开新会话）
curl -s -D - -o /dev/null -X PUT \
     -H 'Content-Range: bytes 0-1048575/3145728' \
     --upload-file /tmp/ck_aa  $B/files/big.bin
#  → HTTP 200 + X-Upload-Offset: 1048576

# ……假设第 2 块传到一半断了。查询服务端已收到多少：
curl -s -D - -o /dev/null "$B/files/big.bin?offset"
#  → HTTP 200 + X-Upload-Offset: 1048576   ← 从这里继续

# 续传（起点偏移写错会被 409 拒绝，响应头同样带回正确偏移，不会传坏）
curl -s -D - -o /dev/null -X PUT \
     -H 'Content-Range: bytes 1048576-2097151/3145728' \
     --upload-file /tmp/ck_ab  $B/files/big.bin
#  → HTTP 200 + X-Upload-Offset: 2097152

# 收尾块（end+1 == total）→ 服务端自动转正
curl -s -D - -o /dev/null -X PUT \
     -H 'Content-Range: bytes 2097152-3145727/3145728' \
     --upload-file /tmp/ck_ac  $B/files/big.bin
#  → HTTP 201 Created
```

响应语义速查：

| 状态 | 含义 | X-Upload-Offset |
|---|---|---|
| 200 | 块已收下，尚未完成 | 已收到的总字节数 |
| 201 | 收尾块，文件已转正 | — |
| 409 | 起点偏移与服务端不一致 | **正确**偏移（按它重传） |
| 400 | Content-Range 格式非法 / 连接中断 | — |

约定：要求客户端知道总大小（`bytes s-e/total`），不支持 `bytes */total`；
起点=0 会作废旧暂存重开会话；中断的块**不**清暂存（那正是续传起点）。

## 目录操作（POST 写操作）

对应 copyparty 用 POST + 查询参数的风格（部分客户端/代理不支持 DELETE 等方法时的等价通道）：

| 方法 | URL | 说明 | curl 示例 |
|---|---|---|---|
| POST | `<父目录URL>?mkdir=名称` | 新建目录 | `curl -X POST "$B/files/?mkdir=photos"` |
| POST | `<源URL>?copy=/卷内目标路径` | 复制文件/目录（目标是已存在目录时放入其中） | `curl -X POST "$B/files/a.txt?copy=/backup/a.txt"` |
| POST | `<源URL>?move=/卷内目标路径` | 移动/改名（跨设备自动降级复制+删除） | `curl -X POST "$B/files/a.txt?move=/backup/"` |
| POST | `<URL>?delete` | 递归删除（= DELETE 方法） | `curl -X POST "$B/files/backup?delete"` |

注意：`copy/move` 的目标是**卷内路径**（不带卷别名，以卷根起算）；`move` 需 `w`，`copy` 需 `rw`，`delete/mkdir` 分别对应 `d`/`w`。

## 鉴权

两条通道并存，按请求自动选择：

**会话 cookie（浏览器）**：一次登录，整个有效期免密。

```sh
# 登录（成功返回 200 + Set-Cookie: mps=…）
curl -c jar.txt -d 'user=alice&pass=secret123' "$B/login"
# 之后带上 cookie 即可
curl -b jar.txt "$B/files/?ls"
# 登出（立即失效）
curl -b jar.txt "$B/logout"
```

- cookie 属性：`HttpOnly`（JS 不可读，XSS 偷不走）+ `SameSite=Lax`（阻断跨站 POST 的 CSRF）+ `Secure`（https 连接自动附加）
- `-sess-life` 调有效期（分钟），默认 20160 = 14 天；会话存内存，**重启即全员下线**
- 登录失败时浏览器被 303 回 `/login?err=1` 显示错误提示；API 客户端得到 401

**Basic Auth（curl / API 脚本）**：每次请求带凭据，无状态。

```sh
curl -u alice:secret123 -T x.bin $B/inbox/x.bin   # 受限卷
```

- 匿名可访问 users 为空的卷（copyparty 同规则：`-v src:alias:perm:users` 里 users 留空=任何人）
- 密码常量时间比较（crypto/subtle）防时序侧信道

**浏览器访问受限卷**时不再吃裸 401，而是收到登录页（`/login` GET 也直接出登录页）；登录成功 303 跳回原地址。

## TLS

```sh
./dist/miniparty -s 3930 -v /nas:files:rwd                      # 自签证书：自动生成 + 缓存 ~/.cache/miniparty/
./dist/miniparty -s 3930 -cert fullchain.pem -key key.pem ...   # 正式证书
./dist/miniparty -p 3929 -s 3930 ...                            # 双端口：明文侧只做 302 → https
```

- 自签证书：ECDSA P-256、10 年有效期、SAN 覆盖 localhost/主机名/所有网卡 IP；**缓存复用**（对应 copyparty cert.py），重启后浏览器不会重新弹"不安全"警告
- `-cert-cache` 换缓存目录 = 换证书（测试隔离用）
- TLS 最低版本 1.2

## 与 copyparty 的 API 差异表

| 能力 | copyparty | miniparty | 说明 |
|---|---|---|---|
| 鉴权 | `?pw=` / `PW:` 头 / basic / cookie 四级链 | session cookie + Basic Auth 双通道 | |
| 密码存储 | argon2id 哈希（配置文件内） | 明文（CLI 参数，常量时间比较） | 存配置文件时应改哈希 |
| TLS | `--cert/--key`，自动自签+缓存 | 同思路：`-s/-cert/-key/-cert-cache` | cert.py 对应物 |
| 会话 | cookie cppwd/cppws，可失效旧会话 | cookie `mps`，内存态（重启下线） | |
| 列目录 | `?ls`（json/纯文本/终端格式/opds/tree…） | `?ls` json + `?ls=t` + `?dots` | 覆盖常用 |
| 打包下载 | `?tar` / `?zip` 多压缩格式 | `?tar` / `?tar=gz` | |
| 上传 | PUT + mPOST 表单 + `?rand/?life/?replace/?ck` 等 | PUT + `?apnd` + Content-Range 续传 | mPOST 未实现 |
| 续传 | up2k：分块+每块 sha512+握手+turbo | Content-Range 单流续传 | up2k 支持多块并行/秒传，协议见 `docs/up2k.txt` |
| `?move/?copy` | 卷内+跨卷 | 卷内 | |
| `?tail/?th/?zget/?q` 等 | ✅ | ❌ | 扩展练习 |
