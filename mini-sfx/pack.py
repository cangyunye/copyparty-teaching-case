#!/usr/bin/env python3
# mini-sfx 打包器（教学版）—— 仿 copyparty 的 scripts/make-sfx.sh + sfx.py encode()
#
# 用法:  python3 pack.py [app目录]  =>  生成 hello-sfx.py
#
# 流程:  app/ 目录 -> 内存 tar -> gzip -> 转义 -> 按 4000 字节切块
#        每块写成一行 '#' 注释追加到 stub.py 之后 -> 单文件 sfx

import gzip
import hashlib
import io
import os
import sys
import tarfile


def tar_of(dirpath):
    """把目录打进内存 tar。

    copyparty 技巧复刻：文件按【扩展名】排序后再入 tar（make-sfx.sh 里的
    sed 's/(.*)\\.(.*)/\\2 \\1/' | sort）。扩展名相同的文件内容相似，
    聚在一起能让压缩器共享字典，压缩率明显更好。
    """
    files = []
    for root, dirs, names in os.walk(dirpath):
        dirs[:] = [d for d in dirs if d != "__pycache__"]  # 同 make-sfx.sh 的清理
        for n in names:
            if n.endswith(".pyc"):
                continue
            p = os.path.join(root, n)
            # 保留 "app/..." 前缀：archive 内的路径必须与 loader 的
            # sys.path + import 约定一致（第一次写成 relpath(p, dirpath)
            # 把前缀剥掉了，import 却从源码目录静默成功，很难察觉）
            arc = p.replace(os.sep, "/")
            files.append((arc, p))
    files.sort(key=lambda x: (x[0].rsplit(".", 1)[-1], x[0]))

    bio = io.BytesIO()
    with tarfile.open(fileobj=bio, mode="w") as tf:
        for arc, p in files:
            ti = tf.gettarinfo(p, arcname=arc)
            ti.uid = ti.gid = 0
            ti.uname = ti.gname = ""
            with open(p, "rb") as f:
                tf.addfile(ti, f)
    return gzip.compress(bio.getvalue(), 9)


def escape(buf):
    """二进制 -> 可放进 '#' 注释的字节流。

    只有 4 种字节不能出现在 Python 注释行里：\\n（结束注释）、\\r、\\x00
    （部分解析器会炸）以及 ? 本身（作转义前导符）。
    copyparty 同款方案，代价约 1.5%；对比 base64 要 +33%。
    """
    return (
        buf.replace(b"?", b"??")
        .replace(b"\x00", b"?0")
        .replace(b"\r", b"?r")
        .replace(b"\n", b"?n")
    )


def chunk(ebuf, limit=4000):
    """把转义后的 payload 切成块。关键细节：不能把 ??/?0 这类
    转义对从中间切开，所以块尾若是 '?'，边界要往前挪（sfx.py 同款）。

    踩坑记录：最初写成 min(limit, len(ebuf))，当最后一个转义对恰好
    顶到块尾时 ep 会被一路回退到 0，产生空块 -> 死循环。copyparty
    原版用固定的 ep=4090（允许超出缓冲区末尾）恰好躲开了这个坑；
    这里补一个 ep==0 的显式保护，把整对转义字节挪到下一块。
    """
    chunks = []
    while ebuf:
        ep = min(limit, len(ebuf))
        while ep:
            a = ebuf.rfind(b"?", 0, ep)
            if a < 0 or ep - a > 2:
                break
            ep = a
        if not ep:
            ep = min(2, len(ebuf))
        chunks.append(ebuf[:ep])
        ebuf = ebuf[ep:]
    return chunks


def main():
    appdir = sys.argv[1] if len(sys.argv) > 1 else "app"
    with open(os.path.join(os.path.dirname(__file__), "stub.py"), encoding="utf-8") as f:
        stub = f.read()

    tgz = tar_of(appdir)
    cksum = hashlib.sha1(tgz).hexdigest()[:24]
    stub = stub.replace('VER = None', 'VER = "1.0.0"')
    stub = stub.replace("SIZE = None", "SIZE = %d" % len(tgz))
    stub = stub.replace("CKSUM = None", 'CKSUM = "%s"' % cksum)

    ebuf = escape(tgz)
    parts = [stub.rstrip("\n").encode("utf-8") + b"\n#__PAYLOAD__\n#"]
    for c in chunk(ebuf):
        parts.append(b"\n#" + c)
    parts.append(b"\n\n")

    out = os.path.join(os.path.dirname(__file__), "hello-sfx.py")
    with open(out, "wb") as f:
        f.write(b"".join(parts))

    raw_dir = sum(
        os.path.getsize(os.path.join(r, n))
        for r, ds, ns in os.walk(appdir)
        for n in ns
        if "__pycache__" not in r and not n.endswith(".pyc")
    )
    print("app dir      : %7d bytes" % raw_dir)
    print("tar.gz       : %7d bytes" % len(tgz))
    print("escaped      : %7d bytes (+%.1f%%)" % (len(ebuf), (len(ebuf) - len(tgz)) / len(tgz) * 100))
    print("sfx file     : %7d bytes -> %s" % (os.path.getsize(out), out))


if __name__ == "__main__":
    main()
