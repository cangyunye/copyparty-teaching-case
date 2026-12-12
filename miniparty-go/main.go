// miniparty —— copyparty 核心设计的 Go 教学复刻
//
// 对应关系（copyparty → miniparty）：
//   __main__.py  的参数解析/启动横幅      → main.go
//   authsrv.py   的卷模型                 → volumes.go
//   svchub.py    的账户/权限判定          → server.go（identify / allow）
//   httpcli.py   的 .gz editions 直吐     → assets.go（本次迁移最核心的一招）
//   httpcli.py   的下载/上传流式处理       → server.go（ServeContent / PUT）
//
// 刻意不复刻的部分（教学取舍，见 README）：
//   up2k 分块续传、缩略图/转码、ftp/tftp/sftp、sqlite 索引、TLS
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// version 由构建脚本注入：-ldflags "-X main.version=..."
// （对应 make-sfx.sh 用 sed 改写 __version__.py 的那一步——
// 编译型语言的对应物是链接期变量注入，不再需要改源码）
var version = "dev"

// volList / accList 支持命令行重复传参：
//   -v /data:files:rw:alice,bob   -v /data2:files2:r
//   -a alice:secret123
type volList []string

func (v *volList) String() string     { return strings.Join(*v, " ") }
func (v *volList) Set(s string) error { *v = append(*v, s); return nil }

type accList []string

func (a *accList) String() string     { return strings.Join(*a, " ") }
func (a *accList) Set(s string) error { *a = append(*a, s); return nil }

func main() {
	var vols volList
	var accs accList
	port := flag.Int("p", 3929, "明文 HTTP 端口（0=关闭；与 -s 同开时此端口只做 https 跳转）")
	sport := flag.Int("s", 0, "HTTPS 端口（0=关闭；证书来自 -cert/-key，缺省自动自签并缓存）")
	certF := flag.String("cert", "", "TLS 证书 pem 路径（留空 = 自动生成自签证书）")
	keyF := flag.String("key", "", "TLS 私钥 pem 路径")
	certCache := flag.String("cert-cache", "", "自签证书缓存目录（默认 ~/.cache/miniparty；换目录=换证书）")
	sessLife := flag.Int("sess-life", 20160, "登录会话有效期（分钟），默认 14 天")
	flag.Var(&vols, "v", "卷: 源路径:URL别名:权限:账户列表，如 -v /data:files:rw 或 -v /data:files:rw:alice,bob")
	flag.Var(&accs, "a", "账户: 用户名:密码，如 -a alice:secret123")
	flag.Parse()

	if len(vols) == 0 {
		fmt.Fprintln(os.Stderr, "至少需要一个卷，例如：")
		fmt.Fprintln(os.Stderr, "  miniparty -v /some/dir:files:rwd")
		os.Exit(2)
	}

	srv := NewServer()
	srv.sess = NewSessions(time.Duration(*sessLife) * time.Minute)

	// ---- 卷与账户装配（authsrv.py 的 AuthSrv 初始化对应物）----
	for _, spec := range vols {
		if err := srv.AddVol(spec); err != nil {
			fmt.Fprintln(os.Stderr, "卷配置错误:", err)
			os.Exit(2)
		}
	}
	for _, spec := range accs {
		if err := srv.AddAcc(spec); err != nil {
			fmt.Fprintln(os.Stderr, "账户配置错误:", err)
			os.Exit(2)
		}
	}

	// ---- 可选依赖探测：copyparty 的 try: import / except → HAVE_X 模式 ----
	// Go 的对应物是探测外部程序（exec.LookPath），而不是探测包——
	// 因为编译型语言的依赖在构建期就固定了，运行期弹性来自子进程。
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		srv.ffmpeg = true
	}

	// ---- 启动横幅（仿 copyparty 的启动输出风格）----
	fmt.Printf("miniparty %s (%s %s/%s) —— copyparty 设计的 Go 教学复刻\n",
		version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	for _, v := range srv.vols {
		who := "任何人"
		if len(v.Users) > 0 {
			who = strings.Join(v.Users, ",")
		}
		fmt.Printf("  卷  %-30s → /%-14s [%s] %s\n", v.Root, v.Alias, v.Perms, who)
	}
	fmt.Printf("  账户  %d 个（copyparty 用 argon2id 哈希；此处明文+常量时间比较，纯教学）\n", len(srv.accs))
	fmt.Printf("  ffmpeg  %s（可选依赖探测演示，对应 util.py 的 HAVE_MAGIC 模式）\n",
		map[bool]string{true: "已检测到", false: "未检测到"}[srv.ffmpeg])
	fmt.Printf("  会话   cookie 登录有效期 %d 分钟（浏览器一次登录；curl/API 走 Basic Auth 不受影响）\n", *sessLife)

	// ---- TLS：对应 cert.py（自签自动生成 + 缓存）----
	if *sport > 0 {
		srv.tlsOn = true
		ln, src, err := ListenTLS(*sport, *certF, *keyF, *certCache)
		if err != nil {
			fmt.Fprintln(os.Stderr, "TLS 启动失败:", err)
			os.Exit(1)
		}
		srcDesc := "自签（缓存在 " + src + " 的目录）"
		if *certF != "" {
			srcDesc = "证书文件 " + src
		}
		fmt.Printf("  TLS    https://127.0.0.1:%d/   证书: %s\n", *sport, srcDesc)
		if *port > 0 {
			srv.redirTLS = *sport // 明文端口整体跳 https
			go http.Serve(ln, srv)
		} else {
			fmt.Printf("  监听  https://127.0.0.1:%d/   Ctrl-C 退出\n\n", *sport)
			if err := http.Serve(ln, srv); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "监听失败:", err)
		os.Exit(1)
	}
	scheme := "http"
	if srv.redirTLS > 0 {
		scheme = "https(由明文端口跳转)"
	}
	fmt.Printf("  监听  %s://127.0.0.1:%d/   Ctrl-C 退出\n\n", scheme, *port)
	if err := http.Serve(ln, srv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
