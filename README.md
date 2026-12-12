# copyparty 解析：一个"极小单文件"是怎么装下整个文件服务器的

> 教学案例 | 基于 copyparty v1.20.26 源码与官方 release 实测
> 实验代码见本目录 [`mini-sfx/`](./mini-sfx/)（已全部运行验证）

---

## 0. 一句话结论

**copyparty 并不是把几万行代码"编译成了一个极小的 Python 文件"。**
它是一个正常的多模块 Python 项目（约 30 个模块、1.6MB Python 源码 + 整个 Web 前端 + 若干依赖库），在**构建期**被极限压缩后，以"Python 注释"的伪装形态拼接在一个 **5KB 的加载器**后面，形成一个明文、合法、可直接执行的**自解压 polyglot 文件**。

所谓"极小"，不是代码极小，而是**打包工程做到极限**：1.15MB 的 `copyparty-sfx.py`，解开后是 **2.8MB、184 个文件**，包含 HTTP/FTP/TFTP 服务器、带账户系统的 Web UI、断点续传上传、缩略图、音频转码、mDNS 发现等全部功能。

---

## 1. 实测：1,206,486 字节里装了什么

对官方 release（v1.20.26 的 `copyparty-sfx.py`）逐字节拆解：

| 组成 | 大小 | 说明 |
|---|---|---|
| **Python 加载器 stub** | 5,128 B | 定位/校验/解包/启动，全部逻辑 |
| **tar.gz payload（压缩态）** | 1,182,618 B | 真正的应用 |
| **转义开销** | +18,178 B（**+1.5%**） | 让二进制能藏进注释行的代价 |
| **发行文件合计** | **1,206,486 B** | ≈ 1.15 MB |
| 解压后（对照） | 2,857,538 B / 184 个文件 | 压缩率 ≈ 2.4:1 |

payload 内容构成（解压后按目录）：

| 目录 | 大小 | 内容 |
|---|---|---|
| `copyparty/` | 2,237 KB | 主程序（py 源码 2,026 KB + 已 gzip 的前端资源 668 KB） |
| `j2/` | 254 KB | vendor 的 jinja2 + markupsafe（模板引擎） |
| `ftp/` | 180 KB | vendor 的 pyftpdlib（FTP 服务器） |
| `partftpy/` | 60 KB | vendor 的 TFTP 服务器 |
| `py37/` | 47 KB | ipaddress 向后移植（老 Python 兼容垫片） |
| `magic/` | 12 KB | vendor 的 python-magic（文件类型识别） |

最大的单文件是 `copyparty/httpcli.py`（266 KB）——HTTP 客户端逻辑一个模块就占了整个发行文件的五分之一（解压后口径）。

---

## 2. 核心机制：polyglot 自解压包

### 2.1 文件结构

```
┌─────────────────────────────────────────────┐
│ #!/usr/bin/env python3                      │ ← stub.py：5KB 加载器
│ # coding: L1                    ★关键       │    （合法 Python 源码）
│ VER = "1.20.26"                             │
│ SIZE = 1182618                              │
│ CKSUM = "d41d8cd98f00b204e980"              │
│ def get_payload(): ...                      │
│ def unpack(top): ...                        │
│ def main(): ...                             │
│ if __name__ == "__main__": main()           │
├─────────────────────────────────────────────┤
│                                             │
│ # eof                                       │ ← 载荷起始标记
│ # <二进制字节流，每 4090 字节一行，行首加 #> │ ← tar.gz，
│ # <……>                                      │    伪装成注释行
│ # <……>                                      │    （Python 会整段跳过）
└─────────────────────────────────────────────┘
        ↑ 这个文件同时是：合法 Python 脚本 + gzip 容器
```

`file` 对它的判定很诚实：`a /usr/bin/env python3 script executable (binary data)`。

### 2.2 编码：二进制如何藏进注释（scripts/sfx.py `encode()`）

注释行里唯一不允许的字节是换行。所以只需要处理 4 种"危险"字节：

| 原始字节 | 编码为 |
|---|---|
| `?` | `??` |
| `\x00` | `?0` |
| `\r` | `?r` |
| `\n` | `?n` |

转义后按 4090 字节切块，每块写成一行 `\n#` + 数据。**全程无需 base64**：实测开销 1.5%，而 base64 是 **+33.3%**（1,182,618 → 1,576,824 B）。这 300KB 的差距就是这个方案存在的理由。

两个精妙的细节（都是我在复刻时踩过的坑，见 §6.2）：

- **`# coding: L1`（sfx.py 第 2 行）**：payload 含 gzip 魔数 `0x1f 0x8b` 等任意字节，Python 默认按 UTF-8 解码源文件会直接 `SyntaxError`。Latin-1 是单字节全映射编码，任何字节序列都合法。
- **`rfind(b"?", 0, ep)` 边界回退**：切块时若块尾正好是 `?`，可能把 `??`/`?0` 转义对切成两半，解码端就炸了。所以边界要往回挪，直到不落在转义对中间。原版用固定的 `ep = 4090`（允许超出缓冲区末尾）还顺带躲开了"回退到 0 产生空块→死循环"的坑。

另一个巧思：标记串 `ptn = b"\n# eof\n#"` 在**源码里写成转义序列**（反斜杠+n 两个字符），裸换行只存在于 payload 区，因此运行期 `find()` 永远不会命中 stub 自己。

### 2.3 运行时：五步启动（scripts/sfx.py `get_payload()` → `unpack()` → `run()`）

```
① 读 __file__（读自己！）→ 定位 "# eof" 标记 → 剥 "\n#" → 反转义
② sha1 校验（CKSUM 在构建期写死在 stub 里，防损坏）
③ 解包到 ~/.cache/pe-copyparty.<uid>（PID 后缀暂存目录，成功后
   symlink/改名原子切换；版本 tag 文件命中则跳过解包——二次启动秒开）
④ sys.path.insert(0, 解包目录)
⑤ from copyparty.__main__ import main; main()
```

细节：解包目录带 `STAMP` 版本标记，新版本 sfx 会触发重新解包并替换 symlink，旧目录原子退役；Windows 上退化为交互确认后退出。

### 2.4 为什么不用现成方案

| 方案 | 问题 |
|---|---|
| base64 payload | +33% 体积 |
| `.pyz` zipapp | ZIP 无字典压缩，更大；且项目也确实提供了 pyz 作为备选（`scripts/make-pyz.sh` + 60 行的 `ziploader.py`），自称"性能略差、压缩差、安全性差" |
| PyInstaller | 数十 MB；README 明说"不推荐"——那是个"你自求多福"的应急形态 |
| 明文多文件目录 | 不能"一个文件 scp 到任何机器就跑" |

而 SFX 是**明文**的：`less copyparty-sfx.py` 就能审计加载器源码，`grep` 就能找到版本号——对"我要把这个黑盒文件放到我服务器上跑"的用户，这是实打实的安全论据。

---

## 3. 极限压缩流水线：`make-sfx.sh` 的十三板斧

700 行的构建脚本，每一招都有量化收益（注释里自带数字）：

1. **vendor 依赖 + 外科手术式裁剪**：下载 jinja2/pyftpdlib/partftpy/magic 的源码包，用 awk/sed **按函数/按类切割**——砍掉 jinja2 的 i18n 扩展、各种 Loader、bccache、sandbox、async 支持；砍掉 pyftpdlib 的 authorizers 大半和 prefork。`rm magic/compat.py`、`rm markupsafe/_speedups.c`。
2. **tokenize 级去注释/文档串**（`scripts/uncomment.py`）：用 Python 的 `tokenize` 模块逐 token 处理，docstring 替换成 `"a"`；含 "copyright/license" 的字符串**保留**（合规要求）。多进程并行跑全树。
3. **strip_hints 去类型标注**：构建期剥掉所有 type hints（既省体积又兼容老 Python）。
4. **前端资源构建期 gzip，运行期直吐**：`.js/.css` 全部 zopfli/pigz -11 预压缩，HTTP 服务时若客户端 `Accept-Encoding: gzip` 则直接回吐 `.gz` 文件并置 `Content-Encoding: gzip`（`copyparty/httpcli.py:4746` 起，甚至处理了 IE6 SV1 的怪癖、支持给不支持的老浏览器现场解压）。**一份压缩，存储和传输双省**。
5. **CSS 用 awk 手写压缩器 + `unexpand -t4`**（空格→tab，提高 bzip2/gzip 压缩率；注释原话："up2k goes from 28k to 22k laff"）。
6. **tar 按扩展名排序**：文件列表 `sed 's/(.*)\.(.*)/\2 \1/' | sort`——同类文件内容相似，聚在一起共享压缩字典；再把不可压缩的 `.gz` 挪到最后（不污染字典）。
7. **bzip2 压缩级 2–9 并行全试**，用经验公式 `非换行字节数 + 换行数×3` 挑最优（换行在转义编码里成本翻倍，公式是在逼近最终 sfx 的真实大小），也支持 gz/xz/zopfli。
8. **stub 自身再 minify**：`encode()` 剥掉 `# skip 1` 调试块、折叠连续空行、行首空格换 tab，再注入 VER/SIZE/CKSUM。
9. **功能裁剪开关**：`no-ftp`(-30k) `no-tfp`(-10k) `no-sfp` `no-smb`(-3.5k) `no-z`(-14k) `no-pf`(-12k)——直接删模块，并把 argparse 的 help 文本改成 "not available in this build"。
10. **前端功能裁剪**：`no-cm`(markdown 编辑器 -89k) `no-hl`(语法高亮 -41k) `no-fnt`(字体 -9k)。官方数据：v1.14.2 从 700k → 495k。
11. **语言包过滤**：`lang eng|nor` 只保留指定翻译。
12. **构建卫生**：删 `.pyc`/`__pycache__`/`py.typed`；特别地，**删 `.DS_Store` 防止 macOS 把你的局域网 IP 打进发行包**（脚本原注释："wtf apple"）。
13. **分发形态矩阵**：同一份源码 → sfx / pyz / pypi wheel / docker / pyinstaller exe / nuitka，各有取舍。

---

## 4. 设计哲学：为什么值得学

### 4.1 发行物 = 单个明文文件

"scp 一个文件到任何有 Python 的机器就能跑"——不装依赖、不进 venv、不碰 pip，明文可审计。这决定了上面所有工程选择。

### 4.2 依赖三层策略（核心架构决策）

```
第 1 层：标准库骨干（零依赖底线）
  http.server / socket / ssl / sqlite3 / threading / argparse / tarfile ...
第 2 层：构建期 vendor 的纯 Python 库（打进 sfx）
  jinja2（HTML 渲染） pyftpdlib（FTP） partftpy（TFTP） python-magic
第 3 层：运行期可选增强（探测到就用，探测不到就降级）
  PIL/pyvips/ffmpeg → 缩略图与转码
  paramiko → SFTP    argon2-cffi → 密码哈希
  模式：try: import magic; HAVE_MAGIC=True / except: HAVE_MAGIC=False
       （copyparty/util.py:231，全项目统一风格）
```

这个三层结构让"最小可用集"极小，而"全功能体验"按机器能力弹性生长——这是它能"单文件装下这么多功能"的第二个答案：**很多功能本来就不是它自己实现的**。

### 4.3 极端兼容性执念

同一份源码同时支持 Python 2.7 和 3.x（`scripts/py2/queue` 垫片、`unicode` shim、构建期 strip_hints）；`from __future__ import ...` 全员标配。教学价值在于**它展示了"兼容垫片"可以系统化地做**，尽管 2026 年的今天这条执念的收益已经变小。

### 4.4 运行时工程

解包缓存 + 版本标记 + symlink 原子切换 + `--sfx-tpoke` 让主进程感知 sfx 位置；还支持从已解包目录 `re` 打包（`make-sfx.sh re`）。

---

## 5. 迁移到 Go / Rust：可行，但"小"的含义会变

### 5.1 结论先行

- **功能迁移：完全可行**。copyparty 的核心是协议实现 + 文件系统操作 + sqlite 索引，全是 Go/Rust 的舒适区。
- **体积体验：会更"大"但更"独立"**。Python 版的 1.15MB 前提是"机器上已有 Python 运行时（发行版负责安全更新）"；Go/Rust 是自包含二进制，hello world 就 1.2–2MB，带 net/http + 模板 + sqlite 实际会到 **8–15MB**。
- **打包技巧：大部分直接作废**，因为编译型语言没有"注释承载载荷"的问题，也没有"运行时 import"的问题。

### 5.2 技术映射表

| copyparty 的技术 | Go 等价物 | Rust 等价物 | 是否还需要 |
|---|---|---|---|
| 注注释行 payload + 1.5% 转义 | `//go:embed` | `include_bytes!` / `include_dir` | ❌ 不需要（原生能力，零开销） |
| build 期 gz + `Content-Encoding` 直吐 | embed `.gz` + 同样的判断逻辑 | 同左 | ✅ **照搬，依然是最划算的一招** |
| tokenize 去注释/strip_hints | —（编译产物无注释） | — | ❌ 无意义 |
| `no-ftp`/`no-cm` 功能裁剪 | build tags | cargo features | ✅ 概念保留，机制更正规 |
| tar 按扩展名排序/bzip2 海选 | —（逐资源压缩即可） | — | ❌ 无意义 |
| vendor+裁剪 jinja2/pyftpdlib | stdlib `html/template` + 自写 FTP 或 `goftp` | `minijinja`/`askama` + `libunftp` | ⚠️ 换生态，"裁剪"变成"选型" |
| 运行期探测可选依赖 | 启动时 `exec.LookPath("ffmpeg")` | 同左 | ✅ 照搬（子进程调 ffmpeg 模式完全通用） |
| 解包临时目录 + symlink 切换 | 不需要（内存直读 embed 资源） | 不需要 | ❌ 不需要（这正是编译型的红利） |
| `# coding: L1`、py2/3 双兼容 | — | — | ❌ 时代的眼泪 |

### 5.3 Go 版核心草图（真实的惯用法，~30 行）

```go
package main

import (
    "embed"
    "net/http"
    "strings"
)

//go:embed web                        // web/ 下放预先 gzip 好的 .gz 资源
var webFS embed.FS

func main() {
    h := http.FileServer(http.FS(webFS))
    http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
        if strings.HasSuffix(r.URL.Path, ".gz") {          // 与 httpcli.py 同思路
            w.Header().Set("Content-Encoding", "gzip")
            r.URL.Path = strings.TrimSuffix(r.URL.Path, ".gz")
        }
        h.ServeHTTP(w, r)
    })
    http.ListenAndServe(":3923", nil)
}
```

### 5.4 交换清单

**得到**：无运行时依赖（没有 Python 的机器也能跑）、goroutine 并发（无 GIL，长连接/大并发场景收益明显）、启动即用（无解包步骤）、内存安全（Rust）、编译期类型检查。

**失去**：
1. **明文可审计**——二进制没法 `less`；缓解：开源 + SBOM + reproducible build；
2. **"运行时由发行版持续打补丁"**——Python 版的 SSL/解析器漏洞跟着系统 Python 自动修；自包含二进制的安全更新责任回到发行者，需要 CI 重建流水线；
3. **运行时可塑性**——用户改一行 `.py` 就能热改行为、可选依赖按机器弹性启用的模式没了（Go 有 plugin 但基本不可用）；
4. **"一个明文文件既是源码又是程序"**的浪漫。

**体积参考**：同类开源项目的现实——filebrowser（Go）≈ 20MB+、dufs（Rust）≈ 8MB 左右。有人用 Rust + `opt-level = "z"` + LTO + panic=abort 把功能齐全的 Web 服务压到 1–2MB，但要付出依赖面收窄的代价。

### 5.5 迁移建议

- 目标是"部署简单、性能好" → **Go**：embed + net/http + modernc.org/sqlite（纯 Go 无 cgo），一次交叉编译全平台。
- 目标是"极致体积与安全" → **Rust**：axum/hyper + rusqlite，features 做裁剪。
- 目标是保留"可审计、可热改、零构建"的用户体验 → **别迁**，copyparty 的形态本身就是它的产品决策。
- 无论迁不迁，**up2k 的分块哈希续传协议、卷/账户模型、事件钩子设计都与语言无关**，这些才是项目真正的资产（见 `docs/devnotes.md` 的 design 章节）。

---

## 6. 动手实验：复刻一个 mini-SFX（已验证可运行）

### 6.1 文件与复现

```
mini-sfx/
├── stub.py        # 97 行加载器：定位→校验→解包→import（含全部教学注释）
├── pack.py        # 打包器：tar(按扩展名排序)→gzip→转义→切块→拼装
├── app/
│   ├── main.py    # 示例应用
│   └── note.txt   # 示例数据
└── hello-sfx.py   # 构建产物（3893 字节的单文件程序）
```

```sh
cd mini-sfx
python3 pack.py              # 构建
python3 hello-sfx.py --demo  # 运行（第一次解包，第二次直接复用缓存）
```

实测输出：

```
app dir      :     529 bytes
tar.gz       :     620 bytes
escaped      :     637 bytes (+2.7%)
sfx file     :    3893 bytes -> hello-sfx.py

[sfx] version 1.0.0 (620 bytes) unpacked to /var/folders/.../mini-sfx-53138837
hello from inside a single-file python sfx!
note.txt says : payload 里不只能放代码——图片、字体、sqlite 库、任何二进制都可以……
command args  : ['--demo']
[sfx] found existing unpack at /var/folders/.../mini-sfx-53138837   ← 二次启动
```

观察点：
- `file hello-sfx.py` → `a /usr/bin/env python3 script executable (binary data)`（与官方 sfx 判定一致）
- `python3 -c "import ast; ast.parse(open('hello-sfx.py', encoding='latin-1').read())"` → 是合法 Python
- `less hello-sfx.py` 往下翻——payload 就是一行行 `#` 开头的乱码注释
- 手改 `CKSUM` 一位再运行 → 体会校验兜底

### 6.2 复刻时踩的三个坑（原版代码的教学价值所在）

1. **忘了 `# coding: L1`**：payload 里的 gzip 魔数让 Python 按 UTF-8 解析源码直接 `SyntaxError`。→ 这就是官方 stub 第 2 行那句话存在的理由。
2. **`chunk()` 死循环**：把 copyparty 的固定 `ep = 4090` 改写为 `min(limit, len(ebuf))` 后，最后一个转义对顶到块尾时边界回退到 0，产生空块无限循环。→ 官方那"看似多余"的 `rfind` 回退逻辑其实同时防两个坑：转义对不被切断、边界永不塌缩到 0。
3. **`relpath` 剥掉了 `app/` 前缀 + `__pycache__` 混进 tar**：更阴险的是 import 从**源码目录**静默成功掩盖了前缀问题。→ `make-sfx.sh` 里 `find -name __pycache__ -delete` 和文件清单白名单（`scripts/sfx.ls`）就是防这类事故的。

### 6.3 进阶练习

1. 给 mini-sfx 加"多版本共存"：参照官方 `unpack()` 的 PID 暂存目录 + symlink 原子切换。
2. 把 `tar.gz` 换成 `tar.bz2` 并实现官方的 2–9 级海选，测量 mini 数据上各省多少字节。
3. 在 app 里放一张图片和 `.gz` 预压缩资源，验证"扩展名排序前后"的 payload 大小差。
4. 用 base64 重写编码器，与转义方案对比体积（预期 +33%）。
5. 实现 `--no-xxx` 裁剪开关：构建期从 payload 里剔除指定模块并改写 loader 行为。
6. 逆向练习：只用 `head/grep/tail`，从真实的 `copyparty-sfx.py` 里找出它的版本号、打包时间和载荷偏移（答案都在前 5KB 里）。

---

## 7. 思考题

1. 官方加载器读取的是 `__file__` 而不是 `sys.argv[0]`——通过 symlink 或 stdin 管道执行时各会发生什么？
2. 注释载荷方案为什么不能推广到"向 Python 包导入任意字节码"？`zipimport` 与它解决的是同一问题的哪一面？
3. 如果允许改变"明文"约束，1.15MB 还能再压掉多少？（提示：xz 方案官方注释说"tiny bit smaller, but needs modern python"——为什么 xz 会限制 Python 版本？）
4. Go/Rust 的 embed 方案没有"解包到磁盘"步骤，copyparty 却必须落盘——列出两个由 Python import 机制决定的硬原因。
5. §4.2 的三层依赖策略中，第 2 层（vendor）在第 3 层（可选依赖）面前为什么不能同样"运行期可选"？两者边界由什么决定？

---

## 8. Go 实物复刻（§5 的落地验证）

§5.3 的草图已经实现为可运行的完整项目：**[miniparty-go/](./miniparty-go/)**。
卷模型（同款 `-v` 语法）、Basic Auth、Web UI、`.gz` editions 直吐、流式上传（tmp+原子 rename）、
可选依赖探测、路径防逃逸全部落地；19 项 curl 冒烟 + `-race` 检测 + 500MB 逐字节比对 +
Playwright 浏览器测试全过。产物 5.5MB 单文件二进制，一条命令交叉编译 darwin/linux/windows。
映射细节、体积表与"哪些机关在编译型语言里消失"见其 README。

---

## 附：本文事实来源

- 官方 release 实测：`copyparty-sfx.py` v1.20.26（1,206,486 B），tar 成员统计与转义开销为逐字节解析结果
- `scripts/sfx.py`（编码/解码/解包/运行，`# coding: L1` 在第 2 行）
- `scripts/make-sfx.sh`（十三板斧全部出处；体积收益数字来自脚本自带注释）
- `scripts/uncomment.py`、`scripts/ziploader.py`、`scripts/sfx.ls`
- `copyparty/httpcli.py:4746-4799`（.gz 直吐）、`copyparty/util.py:231`（可选依赖模式）
- `docs/devnotes.md`（sfx repack、vendored dependencies、build from scratch）
- mini-sfx 为本案例复刻实现，macOS + Python 3.14 实测通过
