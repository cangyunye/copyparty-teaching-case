#!/bin/bash
# miniparty 构建脚本
#
# 思想上对应 copyparty 的 make-sfx.sh：构建期做尽可能多的事，运行期只留必要的。
# 但目标从"塞进一个 py 文件"换成了"塞进一个原生二进制"：
#   copyparty 的 strip_hints / uncomment.py / "# coding: L1" / 注释转义
#   这些机关在编译型语言里全部消失——编译产物天然没有注释、类型标注和编码问题。
# 唯一原样保留的机关：前端资源构建期预 gzip（存储与传输双赢，见 assets.go）。
set -e
cd "$(dirname "$0")"

V="$(date +%Y.%m%d)-$(git rev-parse --short HEAD 2>/dev/null || echo dev)"
LDF="-s -w -X main.version=$V"   # -s -w 去符号表（≈ copyparty 的 strip_hints/uncomment 的对应物）

echo "== 1/3 构建期 gzip 前端资源（copyparty 的 .gz editions 同款）=="
rm -f assets/*.gz
mkdir -p assets
for f in web/*; do
	gzip -9 -c "$f" > "assets/$(basename "$f").gz"
done
ls -l web | awk 'NR>1 {s+=$5} END {printf "   web/ 原始 %d 字节 -> ", s}'
ls -l assets | awk 'NR>1 {s+=$5} END {printf "assets/*.gz %d 字节\n", s}'

echo "== 2/3 编译本机二进制 =="
mkdir -p dist
go build -trimpath -ldflags "$LDF" -o dist/miniparty .

echo "== 3/3 交叉编译（Go 的传统艺能：不装任何交叉工具链）=="
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDF" -o dist/miniparty-linux-amd64 .
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$LDF" -o dist/miniparty-linux-arm64 .
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDF" -o dist/miniparty.exe .

echo
echo "产物："
ls -lh dist | awk 'NR>1 {printf "  %-8s %s\n", $5, $9}'
