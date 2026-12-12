package main

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// 构建期由 build.sh 把 web/*.css/js/html 预压缩成 assets/*.gz 后嵌入二进制。
// 这就是 copyparty 那套"构建期压缩、运行期直吐"的 Go 对应物：
//   - 存储省：二进制里只有 .gz（go:embed 原生支持，没有 copyparty 的 1.5% 转义开销问题）
//   - 传输省：客户端带 Accept-Encoding: gzip 时原样回吐字节（httpcli.py 的 selected_edition=".gz"）
//   - 兼容：老客户端没有 gzip 能力时现场解压再发（httpcli.py 的 decompress 分支，
//     它甚至为 IE6+SV1 写了特判——我们不复刻那个时代的眼泪）
//
//go:embed assets
var assetsFS embed.FS

var assetMime = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
}

// serveAsset 尝试按名字返回内置资源；不存在时返回 false 由调用方兜底。
func serveAsset(w http.ResponseWriter, r *http.Request, name string) bool {
	name = path.Clean("/" + name)[1:] // 去掉前导 /，同时折叠任何 ..
	if name == "" || strings.HasPrefix(name, "..") {
		return false
	}
	gz, err := assetsFS.ReadFile("assets/" + name + ".gz")
	if err != nil {
		return false
	}
	if ct := assetMime[path.Ext(name)]; ct != "" {
		w.Header().Set("Content-Type", ct)
	}

	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
		w.Write(gz)
		return true
	}

	// 老客户端兜底：现场解压（copyparty 对不支持 gzip 的客户端做 decompress 同理）
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return false
	}
	defer zr.Close()
	w.Header().Set("Content-Length", strconv.Itoa(len(gz))) // 不准确，撤掉让它走 chunked
	w.Header().Del("Content-Length")
	io.Copy(w, zr)
	return true
}
