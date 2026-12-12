#!/usr/bin/env python3
# coding: L1
# mini-sfx 加载器（教学版）—— 仿 copyparty 的 scripts/sfx.py
#
# `# coding: L1` 不是装饰：payload 是任意二进制（gzip 魔数 0x1f 0x8b 等），
# 而 Python 解析源码时默认按 UTF-8 解码整个文件，遇到非法字节直接 SyntaxError。
# Latin-1 把 0-255 每个字节一一映射到码点，任何字节序列都是合法源码。
# copyparty 的 scripts/sfx.py 第 2 行同样是 "# coding: L1"。
#
# 这个文件将被打包器改造成单文件可执行脚本：
#   - 前半部分：本文件（合法 Python 源码）
#   - 后半部分：tar.gz payload，伪装成一行行 '#' 注释
#
# 注意 MARKER 的写法：b"\n#__PAYLOAD__\n#" 里的 \n 是"两个字符"（反斜杠+n），
# 不是真正的换行符。源码里永远不会出现裸的 MARKER 字节序列，
# 所以运行期 find() 只能命中文件尾部真正的 payload 边界 —— 这是 copyparty
# 躲避自身标记符冲突的同一招（见 scripts/sfx.py 的 ptn = b"\n# eof\n#"）。

import hashlib
import os
import sys
import tarfile
import tempfile

VER = None
SIZE = None
CKSUM = None

MARKER = b"\n#__PAYLOAD__\n#"
ESC = {b"??": b"?", b"?0": b"\x00", b"?n": b"\n", b"?r": b"\r"}


def get_payload():
    """从本文件自身（__file__）定位并解码 payload，而不是读任何外部文件"""
    with open(os.path.abspath(__file__), "rb") as f:
        buf = f.read().rstrip(b"\r\n")

    a = buf.find(MARKER)
    if a < 0:
        raise SystemExit("corrupt sfx: marker not found")

    # 每行注释开头的 "\n#" 都是打包器写的分隔符，先去掉
    raw = buf[a + len(MARKER):].replace(b"\n#", b"")

    # 再做反转义：?? -> ?  ?0 -> NUL  ?n -> \n  ?r -> \r
    out = bytearray()
    p = 0
    while True:
        i = raw.find(b"?", p)
        if i < 0:
            out += raw[p:]
            break
        out += raw[p:i]
        out += ESC[raw[i:i + 2]]
        p = i + 2
    return bytes(out)


def unpack(data):
    """校验 + 解包到临时目录；带版本标记，二次启动直接复用（copyparty 同款）"""
    cksum = hashlib.sha1(data).hexdigest()[:24]
    if cksum != CKSUM:
        raise SystemExit("corrupt sfx: bad checksum")

    # 用 cksum 而非 VER 做目录名：内容一变就换新目录（copyparty 用 STAMP 同理）
    dest = os.path.join(tempfile.gettempdir(), "mini-sfx-" + cksum[:8])
    done = os.path.join(dest, ".ok")
    if os.path.exists(done):
        print("[sfx] found existing unpack at %s" % dest)
        return dest

    os.makedirs(dest, exist_ok=True)
    tgz = os.path.join(dest, "payload.tgz")
    with open(tgz, "wb") as f:
        f.write(data)

    with tarfile.open(tgz, "r:gz") as tf:
        try:
            tf.extractall(dest, filter="tar")  # py3.12+ 需要显式 filter
        except TypeError:
            tf.extractall(dest)
    os.remove(tgz)
    with open(done, "w") as f:
        f.write("ok\n")
    print("[sfx] version %s (%d bytes) unpacked to %s" % (VER, SIZE, dest))
    return dest


def main():
    dest = unpack(get_payload())
    sys.path.insert(0, dest)
    from app.main import run
    run(dest)


if __name__ == "__main__":
    main()
