#!/usr/bin/env python3
# coding: L1
# mini-sfx åŠ è½½å™¨ï¼ˆæ•™å­¦ç‰ˆï¼‰â€”â€” ä»¿ copyparty çš„ scripts/sfx.py
#
# `# coding: L1` ä¸æ˜¯è£…é¥°ï¼špayload æ˜¯ä»»æ„äºŒè¿›åˆ¶ï¼ˆgzip é­”æ•° 0x1f 0x8b ç­‰ï¼‰ï¼Œ
# è€Œ Python è§£æžæºç æ—¶é»˜è®¤æŒ‰ UTF-8 è§£ç æ•´ä¸ªæ–‡ä»¶ï¼Œé‡åˆ°éžæ³•å­—èŠ‚ç›´æŽ¥ SyntaxErrorã€‚
# Latin-1 æŠŠ 0-255 æ¯ä¸ªå­—èŠ‚ä¸€ä¸€æ˜ å°„åˆ°ç ç‚¹ï¼Œä»»ä½•å­—èŠ‚åºåˆ—éƒ½æ˜¯åˆæ³•æºç ã€‚
# copyparty çš„ scripts/sfx.py ç¬¬ 2 è¡ŒåŒæ ·æ˜¯ "# coding: L1"ã€‚
#
# è¿™ä¸ªæ–‡ä»¶å°†è¢«æ‰“åŒ…å™¨æ”¹é€ æˆå•æ–‡ä»¶å¯æ‰§è¡Œè„šæœ¬ï¼š
#   - å‰åŠéƒ¨åˆ†ï¼šæœ¬æ–‡ä»¶ï¼ˆåˆæ³• Python æºç ï¼‰
#   - åŽåŠéƒ¨åˆ†ï¼štar.gz payloadï¼Œä¼ªè£…æˆä¸€è¡Œè¡Œ '#' æ³¨é‡Š
#
# æ³¨æ„ MARKER çš„å†™æ³•ï¼šb"\n#__PAYLOAD__\n#" é‡Œçš„ \n æ˜¯"ä¸¤ä¸ªå­—ç¬¦"ï¼ˆåæ–œæ +nï¼‰ï¼Œ
# ä¸æ˜¯çœŸæ­£çš„æ¢è¡Œç¬¦ã€‚æºç é‡Œæ°¸è¿œä¸ä¼šå‡ºçŽ°è£¸çš„ MARKER å­—èŠ‚åºåˆ—ï¼Œ
# æ‰€ä»¥è¿è¡ŒæœŸ find() åªèƒ½å‘½ä¸­æ–‡ä»¶å°¾éƒ¨çœŸæ­£çš„ payload è¾¹ç•Œ â€”â€” è¿™æ˜¯ copyparty
# èº²é¿è‡ªèº«æ ‡è®°ç¬¦å†²çªçš„åŒä¸€æ‹›ï¼ˆè§ scripts/sfx.py çš„ ptn = b"\n# eof\n#"ï¼‰ã€‚

import hashlib
import os
import sys
import tarfile
import tempfile

VER = "1.0.0"
SIZE = 620
CKSUM = "53138837795ab4c3c7f34ed9"

MARKER = b"\n#__PAYLOAD__\n#"
ESC = {b"??": b"?", b"?0": b"\x00", b"?n": b"\n", b"?r": b"\r"}


def get_payload():
    """ä»Žæœ¬æ–‡ä»¶è‡ªèº«ï¼ˆ__file__ï¼‰å®šä½å¹¶è§£ç  payloadï¼Œè€Œä¸æ˜¯è¯»ä»»ä½•å¤–éƒ¨æ–‡ä»¶"""
    with open(os.path.abspath(__file__), "rb") as f:
        buf = f.read().rstrip(b"\r\n")

    a = buf.find(MARKER)
    if a < 0:
        raise SystemExit("corrupt sfx: marker not found")

    # æ¯è¡Œæ³¨é‡Šå¼€å¤´çš„ "\n#" éƒ½æ˜¯æ‰“åŒ…å™¨å†™çš„åˆ†éš”ç¬¦ï¼Œå…ˆåŽ»æŽ‰
    raw = buf[a + len(MARKER):].replace(b"\n#", b"")

    # å†åšåè½¬ä¹‰ï¼š?? -> ?  ?0 -> NUL  ?n -> \n  ?r -> \r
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
    """æ ¡éªŒ + è§£åŒ…åˆ°ä¸´æ—¶ç›®å½•ï¼›å¸¦ç‰ˆæœ¬æ ‡è®°ï¼ŒäºŒæ¬¡å¯åŠ¨ç›´æŽ¥å¤ç”¨ï¼ˆcopyparty åŒæ¬¾ï¼‰"""
    cksum = hashlib.sha1(data).hexdigest()[:24]
    if cksum != CKSUM:
        raise SystemExit("corrupt sfx: bad checksum")

    # ç”¨ cksum è€Œéž VER åšç›®å½•åï¼šå†…å®¹ä¸€å˜å°±æ¢æ–°ç›®å½•ï¼ˆcopyparty ç”¨ STAMP åŒç†ï¼‰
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
            tf.extractall(dest, filter="tar")  # py3.12+ éœ€è¦æ˜¾å¼ filter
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
#__PAYLOAD__
#
#‹?0?0?0?0?0ÿíÕMOÔ@ðž÷S<öÔ&PúÆ¾xôèÝ˜Í°îÖl;µ3+[N1âøãc¸¬‹ßEÛN~§¬«Aåby~i2ÓÙét:Ûéß˜0&®ß$Ý”x4QÎ…9tVišŽû³^´[¦mÙ?nt•Ðá‚$òöÊÕdW!AH§­JÍ±«U§Z1jÕZÙ±Ý’‚þ{$Ž'BDFœžÛ=ŠM]vÝ3÷ÿdÅR¬I»b–Ë®cºÅþ7+®&îÿs„1K0^ú^ã)/•Jõ!éDšG¹Ð§J Í¢,¦‘Æ¸Ñ2î°`ØcTù©²ˆ˜ †è?nU5˜DÍiµ#üñªªáà+}a|#‘Ù£éIkúÉïqDBS[´Ýfà',„ âG?0—C¶é¸´)Ä©h±¸ß½¦žºp4à$å0%§V´œêÒ`aH"HÒäpÒE>º!ÏîÝ²¦nŸê“´Íˆ3© ÃÑFKÐ¤‚sôÇ’^”Z½^Ì¯^×å:¨šh8ë$?r?nE».'{IþãRä¿ó{þ[˜ÿ’ÿ•??ä­V®YÿW%ÿGË•ÿ¶cþšÿ6æÿÅEÛñÒj¶»–¯o-öYïõáË…ÏóòÈ·W–¾Ì/äïžfý'²Âï¶™Ýù~q’õzY3Û_=ú´•/8^ìçë;YïÍ×Ë?r§1ID?nƒ›ï³Ým˜¥3¯¬¾Ýæd{óÇ²½ù«çÙþ}9Äà™¼r??>!„B!„B!„Béé»²?0(
#?0
#?0

