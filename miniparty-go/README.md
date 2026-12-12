# miniparty-go —— copyparty 核心设计的 Go 教学复刻

> 这是主文档 [../README.md](../README.md) §5（Go/Rust 迁移分析）的**实物验证**：
> 把 copyparty 的核心设计迁移到 Go，产出真正的原生二进制。
> 全部通过实测：47 项 curl 冒烟测试、`-race` 数据竞争检测、500MB 上传/下载逐字节比对、
> Playwright 真实浏览器 UI 测试（浏览/上传/删除/零 JS 报错）。
>
> **HTTP API 命令速查见 [API.md](./API.md)**（下载/上传/断点续传/目录操作，全部带 curl 示例）。

---

## 1. 与 copyparty 的功能对照

| 能力 | copyparty | miniparty-go | 说明 |
|---|---|---|---|
| 卷模型 `-v 源:别名:权限:账户` | ✅ | ✅ 同语法 | `ParseVol`，users 为空=匿名可用，规则一致 |
| 账户与鉴权 | session cookie + argon2id | **会话 cookie（浏览器登录页）+ Basic Auth 双通道**，常量时间比较 | API.md 鉴权章节 |
| **TLS** | `--cert/--key` + 自签自动生成缓存（cert.py） | **`-s` 自签自动生成缓存（ECDSA P-256/10年/SAN 全网卡）+ `-cert/-key`** | 双端口时明文侧自动 302 |
| 目录浏览 + Web UI | jinja2 渲染 + 大型前端 | embed + vanilla JS (~7KB) | 无构建链，copyparty 前端同样不用打包器 |
| **.gz editions 直吐** | ✅ httpcli.py | ✅ assets.go | **本次迁移原样保留的核心机关**，见 §3 |
| 老客户端兜底解压 | ✅（含 IE6 特判） | ✅（去掉了 IE6 特判） | 时代的眼泪 |
| 流式上传 | ✅ tmp+原子 rename | ✅ tmp+原子 rename | 底线设计完全一致，语言无关 |
| 上传追加 `?apnd` | ✅ | ✅ | |
| **断点续传（上传）** | up2k：分块+sha512+握手 | `Content-Range` 单流续传 | up2k 更强（并行/秒传）；本版协议见 API.md |
| **断点续传（下载）** | ✅ Range | ✅ Range（ServeContent 免费） | |
| **打包下载 `?tar`** | ✅ 多格式 | ✅ `?tar` / `?tar=gz` | |
| **目录操作 API** | `?copy/?move/?delete`、mPOST `act=mkdir` | `POST ?mkdir/?copy/?move/?delete` | 参数名对齐 copyparty |
| `?ls` 列目录 | json/文本/opds/tree… | `?ls` json / `?ls=t` / `?dots` | 覆盖常用子集 |
| 自动创建父目录 | ✅ | ✅ | |
| 断点下载 Range | ✅ | ✅ ServeContent 免费 | |
| 删除（独立权限位） | ✅ `d` | ✅ `d` | |
| 可选依赖探测 | `try: import` → `HAVE_X` | `exec.LookPath("ffmpeg")` | 模式同构：探测→降级 |
| 多协议（ftp/tftp/sftp/smb） | ✅ | ❌ | 扩展练习 |
| up2k 分块哈希续传 | ✅ | ❌ | 协议设计语言无关，见主文档 §5.5 |
| 缩略图/音频转码 | ffmpeg/PIL | ❌ | 留作练习 |
| py2.7~3.x 兼容、SFX 单文件 | ✅ | —（不需要） | 编译型语言天然免掉这些机关 |

## 2. 构建与运行

```sh
./build.sh          # 生成 assets/*.gz → 编译 4 个平台二进制到 dist/
./smoke.sh          # 47 项端到端测试（含断点续传协议全流程）
MINIPARTY_BIN=./dist/miniparty-race ./smoke.sh   # 开数据竞争检测再跑一遍

# 跑起来（语法和 copyparty 一致）：
./dist/miniparty -v /some/dir:files:rwd -p 3929
# 受限卷 + 账户：
./dist/miniparty -v /nas:music:r -v /nas/inbox:inbox:rw:alice -a alice:secret123
# 常用 API（完整版见 API.md）：
curl -T 某文件.bin http://127.0.0.1:3929/files/某文件.bin          # 上传
curl -o 某文件.bin http://127.0.0.1:3929/files/某文件.bin          # 下载
curl -C - -o 某文件.bin http://127.0.0.1:3929/files/某文件.bin     # 断点续传下载
curl -X DELETE http://127.0.0.1:3929/files/某文件.bin              # 删除
curl "$B/files/?ls=t" && curl -o dir.tgz "$B/files/?tar=gz"       # 列目录 / 整目录打包下载
curl -u alice:secret123 -T x http://127.0.0.1:3929/inbox/x        # 受限卷
```

## 3. 迁移中"幸存"的机关：.gz editions（assets.go）

copyparty 在 `httpcli.py` 里的逻辑：同一资源存两份"版本"（plain / `.gz`），
按客户端 `Accept-Encoding` 挑版本直吐，老客户端现场解压。
Go 版**一模一样**，只是"存两份"变成了"构建期压一份、embed 进二进制"：

```
build.sh:  gzip -9 web/app.js > assets/app.js.gz    （7.0KB → 3.5KB）
assets.go: //go:embed assets
           客户端带 Accept-Encoding: gzip → 原样回吐 .gz 字节 + Content-Encoding 头
           不带 → gzip.Reader 现场解压再发（兜底分支）
```

实测（curl 验证过两种分支）：带 gzip 头拿到 3.5KB 压缩字节，`identity` 客户端拿到解压后的原文。
**而 copyparty 其余的机关在 Go 里全部消失**，对照表：

| copyparty 的机关 | 解决的问题 | Go 里的对应物 |
|---|---|---|
| 注释行载荷 + `??/?0` 转义（+1.5%） | 把二进制塞进 py 源码 | `//go:embed`：原生嵌入任意字节，零机关 |
| `# coding: L1` | py 解析器按 UTF-8 读源码会炸 | 不存在：编译产物不是文本 |
| strip_hints / uncomment.py | 去掉类型标注和注释省体积 | `-ldflags "-s -w"` 去符号表（见 §4 体积表） |
| tar 按扩展名排序 | 提升压缩字典复用率 | 不需要：逐文件独立压缩 |
| bzip2 2~9 级海选 | 挑最小压缩级 | 同左（教学版固定 gzip -9） |
| 运行期解包到 ~/.cache + symlink 切换 | import 需要真实文件 | 不需要：embed 直接内存读 |

## 4. 体积实测（2026-11，go1.26.0，darwin/arm64）

| 产物 | 大小 | 备注 |
|---|---|---|
| 默认 `go build` | 8.49 MB | 含 DWARF 与符号表 |
| `-trimpath -ldflags "-s -w"` | **5.5 MB** | 本项目标准产物 |
| linux/amd64 / linux/arm64 / windows | 5.8 / 5.4 / 6.0 MB | 同一条命令交叉编译 |
| upx --best（如安装） | 通常再省 ~60% | 本机未装，未实测 |

对比主文档的口径：copyparty-sfx.py 是 1.15MB，但**前提是机器上已有一个几十 MB、由发行版维护的 Python 运行时**；
miniparty 的 5.5MB 是全部——没有前置依赖。Go 二进制的大小下限由 runtime 决定（hello world ≈ 1.2MB），
本项目的增量来自 net/http + json + embed，已经接近"标准库 Web 服务"的理论最小值。
要再小：upx、或 Rust + `opt-level="z"`（代价见主文档 §5.4）。

## 5. 性能实测（M 系列芯片 + 本机回环，仅供量级参考）

- 500MB 上传：临时文件 → 原子 rename，`cmp` 逐字节一致
- 500MB 下载（单连接 keep-alive）：内存级吞吐（页缓存生效）
- `Range: bytes=419430400-` 精确取 1MB：206，零全量扫描
- `-race` 全量冒烟：无数据竞争报告

copyparty 是"每连接一个 Python 线程"；Go 的对应物是"每连接一个 goroutine"，
由 net/http 自动管理——这是迁移在并发模型上的直接收益（万级长连接不再吃线程栈）。

## 6. 代码导读（共 4 个 Go 文件 + 3 个前端文件，~600 行）

```
main.go      启动横幅/参数解析/可选依赖探测     ← 对应 __main__.py + util.py 的 HAVE_X 模式
volumes.go   卷解析 + safeJoin 路径防逃逸      ← 对应 authsrv.py 的卷模型 + absreal
server.go    路由/鉴权/下载/上传/续传/目录操作   ← 对应 svchub + httpcli（tmp+rename、?ls/?tar/?move 在此）
assets.go    //go:embed + .gz editions        ← 对应 httpcli.py 的资源版本选择
web/         index.html + app.js + style.css  ← vanilla JS，XHR 上传进度（up2k 的远房简化版）
build.sh     预压缩资源 → 注入版本号 → 交叉编译  ← 对应 make-sfx.sh（目标从 .py 变成原生二进制）
smoke.sh     47 项 curl 端到端测试
API.md       HTTP API 命令速查（对照 devnotes.md 的 "# http api" 章节）
```

每个文件头部都标了与 copyparty 源码的对应关系，可对照阅读。

## 7. 若要生产化（按优先级）

1. 密码改哈希存储：配置文件里放 PBKDF2/argon2id 哈希而非明文（CLI 参数里的明文密码仍会出现在 ps/shell history——copyparty 用配置文件+argon2id 的原因）
2. 会话持久化（当前内存态，重启全员下线）；多实例共享需外置存储
3. 登录限速（防爆破）；审计日志
4. 按 copyparty up2k 的协议补分块续传的并行版与秒传（`docs/up2k.txt` 有完整协议描述）
5. 缩略图：exec ffmpeg，注意超时与并发闸（copyparty 用 broker 队列，Go 可用带缓冲 channel 同构实现）

TLS 与会话鉴权已就位（`-s` 自签/正式证书、`/login` 会话 cookie），见 API.md。

## 8. 为什么选 Go 而不是 Rust（本次决策记录）

两者都能完成，决策权重在**教学复刻的成本与标准库覆盖度**：

- net/http + embed + encoding/json + crypto/subtle 全部来自标准库，零第三方依赖——
  这与 copyparty"标准库骨干"的哲学同构，对照阅读时不会混入框架噪音；
- 交叉编译是工具链内建能力，`GOOS=linux go build` 即可，不装任何交叉工具链；
- goroutine ≈ copyparty 的 thread-per-connection 模型，概念上几乎直译。

Rust 版会得到更小的二进制（估计 2~4MB）和更硬的内存安全，但要引入 tokio/axum/rusqlite
一整套生态， async 语义与 copyparty 的线程模型不再同构，教学对照的清晰度下降。
若目标是"极致体积与安全"的生产系统，Rust 是更好的选择——见主文档 §5.4 的交换清单。
