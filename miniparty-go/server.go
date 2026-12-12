package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Server 装配卷与账户，实现 HTTP 路由。
// 对应 copyparty 的 svchub.SvcHub（装配）+ httpsrv/httpcli（请求处理）。
// copyparty 是"每连接一线程"的模型（tcpsrv.py accept 后起 thread）；
// Go 的对应物是每连接一个 goroutine，由 net/http 自动完成——这正是迁移收益之一。
type Server struct {
	vols     []*Vol
	byAlias  map[string]*Vol
	accs     map[string]string // user -> 明文密码（copyparty 存 argon2id 哈希，见 README 取舍）
	sess     *Sessions         // cookie 会话（浏览器通道）；Basic Auth 保留给 curl/API
	tlsOn    bool              // 用于 Cookie Secure 标志提示；逐请求以 r.TLS 为准
	redirTLS int               // >0 时明文端口整体 302 到该 https 端口
	ffmpeg   bool              // 可选依赖探测结果（util.py 的 HAVE_X 模式）
}

const cookieName = "mps"

func NewServer() *Server {
	return &Server{
		byAlias: map[string]*Vol{},
		accs:    map[string]string{},
	}
}

func (s *Server) AddVol(spec string) error {
	v, err := ParseVol(spec)
	if err != nil {
		return err
	}
	if _, dup := s.byAlias[v.Alias]; dup {
		return fmt.Errorf("别名重复: %s", v.Alias)
	}
	if v.Alias == "login" || v.Alias == "logout" {
		return fmt.Errorf("别名 %q 是保留端点，不能用作卷别名", v.Alias)
	}
	s.vols = append(s.vols, v)
	s.byAlias[v.Alias] = v
	return nil
}

func (s *Server) AddAcc(spec string) error {
	parts := strings.SplitN(spec, ":", 2)
	if len(parts) != 2 || parts[0] == "" {
		return fmt.Errorf("账户格式应为 用户名:密码，得到 %q", spec)
	}
	s.accs[parts[0]] = parts[1]
	return nil
}

// respWrap 记录状态码，供访问日志使用（copyparty 的 RootLogger 对应物的极简版）
type respWrap struct {
	http.ResponseWriter
	code int
}

func (w *respWrap) WriteHeader(c int) {
	w.code = c
	w.ResponseWriter.WriteHeader(c)
}

// ServeHTTP = TLS重定向 + 访问日志中间件 + 路由
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 同时开了明文与 TLS 端口时，明文侧只做跳转（copyparty 双端口行为一致）
	if s.redirTLS > 0 && r.TLS == nil {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if s.redirTLS != 443 {
			host = fmt.Sprintf("%s:%d", host, s.redirTLS)
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), 302)
		return
	}
	rw := &respWrap{ResponseWriter: w, code: 200}
	t0 := time.Now()
	s.route(rw, r)
	fmt.Printf("%s %3d %-4s %-30s %s\n",
		r.RemoteAddr, rw.code, r.Method, r.URL.Path, time.Since(t0).Round(time.Millisecond))
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	// /-/ 前缀 = 内置 UI 资源（copyparty 用 /?/ 之类的前缀同理，避免与卷别名冲突）
	if strings.HasPrefix(r.URL.Path, "/-/") {
		if !serveAsset(w, r, strings.TrimPrefix(r.URL.Path, "/-/")) {
			http.Error(w, "404 asset", 404)
		}
		return
	}

	// 保留端点：/login /logout（AddVol 禁止卷占用这两个别名）
	segs := strings.SplitN(strings.Trim(r.URL.Path, "/"), "/", 2)
	switch {
	case segs[0] == "login" && r.Method == http.MethodPost:
		s.handleLogin(w, r)
		return
	case segs[0] == "login":
		// GET /login：直接出登录页（错误密码后 303 回到这里带 ?err=1）
		if wantsHTML(r) && serveAsset(w, r, "login.html") {
			return
		}
		http.Error(w, "405 login requires POST", 405)
		return
	case segs[0] == "logout":
		s.handleLogout(w, r)
		return
	}

	// 鉴权：会话 cookie 优先（浏览器一次登录），Basic Auth 兜底（curl/API 免登录页）
	user, ok := s.identify(w, r)
	if !ok {
		s.authFail(w, r)
		return
	}

	if segs[0] == "" {
		s.serveRoot(w, r)
		return
	}

	v, found := s.byAlias[segs[0]]
	if !found {
		http.Error(w, "404 no such volume", 404)
		return
	}
	rest := ""
	if len(segs) > 1 {
		rest = segs[1]
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.handleGet(w, r, v, user, rest)
	case http.MethodPut:
		s.handlePut(w, r, v, user, rest)
	case http.MethodDelete:
		s.handleDelete(w, r, v, user, rest)
	case http.MethodPost:
		s.handlePost(w, r, v, user, rest)
	default:
		http.Error(w, "405 method not allowed", 405)
	}
}

// identify 校验会话 cookie 与 Basic Auth；返回用户名（匿名=""）与请求是否放行。
// 无效 cookie 静默忽略（当匿名继续走卷判定），无效 Basic 密码则立即拒绝。
// 常量时间比较防时序侧信道——copyparty 的 pwhash.py 对哈希做 hmac 比较同理。
func (s *Server) identify(w http.ResponseWriter, r *http.Request) (string, bool) {
	if c, err := r.Cookie(cookieName); err == nil && c.Value != "" {
		if user, ok := s.sess.Get(c.Value); ok {
			return user, true
		}
	}
	u, p, has := r.BasicAuth()
	if !has {
		return "", true // 匿名放行，卷侧再判定
	}
	want, known := s.accs[u]
	bad := !known || subtle.ConstantTimeCompare([]byte(p), []byte(want)) != 1
	if bad {
		return "", false
	}
	return u, true
}

// authFail：浏览器（Accept: text/html）给登录页，API 客户端给 401 + Basic 挑战。
// copyparty 对浏览器同样回一个登录界面而非裸 401。
func (s *Server) authFail(w http.ResponseWriter, r *http.Request) {
	if wantsHTML(r) && serveAsset(w, r, "login.html") {
		return
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="miniparty"`)
	http.Error(w, "401 this volume needs an account", 401)
}

func wantsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// handleLogin：POST /login  表单字段 user/pass/back。
// 成功：Set-Cookie（HttpOnly+SameSite=Lax，https 连接附加 Secure）；
// 浏览器 303 跳回 back，API 客户端直接拿到 cookie。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "400 "+err.Error(), 400)
		return
	}
	user := r.FormValue("user")
	pass := r.FormValue("pass")
	want, known := s.accs[user]
	if !known || subtle.ConstantTimeCompare([]byte(pass), []byte(want)) != 1 {
		if wantsHTML(r) {
			back := sanitizeBack(r.FormValue("back"))
			// back 做 query 编码：原始地址可能自带 ?json 之类的查询串
			http.Redirect(w, r, "/login?back="+url.QueryEscape(back)+"&err=1", 303)
			return
		}
		http.Error(w, "401 bad credentials", 401)
		return
	}

	tok := s.sess.New(user)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(s.sess.Life().Seconds()),
		HttpOnly: true, // JS 读不到 cookie，XSS 偷不走令牌
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
	if wantsHTML(r) {
		http.Redirect(w, r, sanitizeBack(r.FormValue("back")), 303)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "ok\n")
}

// handleLogout：清除会话（对应 copyparty 的 ?pw=x 登出）
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.sess.Del(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
	if wantsHTML(r) {
		http.Redirect(w, r, "/", 303)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "ok")
}

// sanitizeBack：登录后回跳地址只允许站内路径，防开放重定向
func sanitizeBack(b string) string {
	if strings.HasPrefix(b, "/") && !strings.HasPrefix(b, "//") {
		return b
	}
	return "/"
}

// serveRoot：单卷直接跳过去；多卷给一个入口页（copyparty 多端口/多卷的简化）
func (s *Server) serveRoot(w http.ResponseWriter, r *http.Request) {
	if len(s.vols) == 1 {
		http.Redirect(w, r, "/"+s.vols[0].Alias+"/", 302)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>miniparty</title><h1>📦 miniparty</h1><ul>")
	for _, v := range s.vols {
		who := "任何人"
		if len(v.Users) > 0 {
			who = strings.Join(v.Users, ",")
		}
		fmt.Fprintf(w, `<li><a href="/%s/">/%s/</a> — %s [%s] %s</li>`,
			v.Alias, v.Alias, v.Root, v.Perms, who)
	}
	fmt.Fprintf(w, "</ul>")
}

type Entry struct {
	N  string `json:"n"`           // 文件名
	Sz int64  `json:"sz"`          // 字节
	Mt int64  `json:"mt"`          // unix 秒
	D  bool   `json:"d"`           // 是否目录
}

// handleGet：目录清单(json/?ls/?ls=t) / 打包下载(?tar) / 文件下载（Range 免费提供）
// 参数名尽量与 copyparty 的 devnotes.md "# http api" 对齐，方便对照与脚本复用
func (s *Server) handleGet(w http.ResponseWriter, r *http.Request, v *Vol, user, rest string) {
	if !v.allows(user) {
		s.authFail(w, r)
		return
	}
	if !v.hasPerm('r') {
		http.Error(w, "403 no read permission", 403)
		return
	}

	q := r.URL.Query()
	fsPath := safeJoin(v.Root, rest)

	// ?offset —— 断点续传第一步：查询服务端已经收到多少字节。
	// 有分块暂存(.mp-part-*)时返回其大小；只有成品时返回成品大小+X-Upload-Complete。
	if q.Has("offset") {
		finalFi, ferr := os.Stat(fsPath)
		if pfi, err := os.Stat(partPathFor(fsPath)); err == nil {
			w.Header().Set("X-Upload-Offset", strconv.FormatInt(pfi.Size(), 10))
			w.WriteHeader(200)
			return
		} else if ferr == nil {
			w.Header().Set("X-Upload-Offset", strconv.FormatInt(finalFi.Size(), 10))
			w.Header().Set("X-Upload-Complete", "1")
			w.WriteHeader(200)
			return
		}
		http.Error(w, "404 no upload session", 404)
		return
	}

	fi, err := os.Stat(fsPath)
	if err != nil {
		http.Error(w, "404 not found", 404)
		return
	}

	if fi.IsDir() {
		// ?tar[=gz] —— 把目录下所有内容流式打成 tar（copyparty 的 ?tar 对应物）
		if _, ok := q["tar"]; ok {
			s.streamTar(w, r, fsPath, strings.HasPrefix(q.Get("tar"), "gz"))
			return
		}
		// ?json（UI 用）与 ?ls（copyparty 兼容别名）；?ls=t 纯文本；?dots 显示点文件
		if q.Has("json") || q.Has("ls") {
			if q.Get("ls") == "t" {
				s.listPlain(w, fsPath, q.Has("dots"))
				return
			}
			s.listJSON(w, v, user, rest, fsPath, q.Has("dots"))
			return
		}
		// 目录必须带尾斜杠，浏览器里相对链接才能正确解析
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", 302)
			return
		}
		// UI 本体：走 .gz editions 直吐（assets.go，本次迁移的核心技巧）
		if serveAsset(w, r, "index.html") {
			return
		}
		http.Error(w, "UI 资源缺失，请运行 ./build.sh", 500)
		return
	}

	f, err := os.Open(fsPath)
	if err != nil {
		http.Error(w, "404 not found", 404)
		return
	}
	defer f.Close()

	// ?dl 强制下载（对应 copyparty 的 ?dl → Content-Disposition；裸参数与 ?dl=1 均可）
	if q.Has("dl") {
		w.Header().Set("Content-Disposition",
			mime.FormatMediaType("attachment", map[string]string{"filename": fi.Name()}))
	}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Server) listJSON(w http.ResponseWriter, v *Vol, user, rest, fsPath string, dots bool) {
	entries, err := readDirEntries(fsPath, dots)
	if err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}

	// 注意 rest 可能带尾斜杠差异，统一规范化用于 UI 拼接
	dir := path.Clean("/" + rest)
	if dir == "/" {
		dir = ""
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"vol":     v.Alias,
		"dir":     dir,
		"perm":    v.Perms,
		"user":    user, // UI 头部显示身份 + 决定是否给登出按钮
		"entries": entries,
	})
}

// listPlain：?ls=t —— curl 友好的纯文本清单（大小 TAB 名称）
func (s *Server) listPlain(w http.ResponseWriter, fsPath string, dots bool) {
	entries, err := readDirEntries(fsPath, dots)
	if err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	for _, e := range entries {
		if e.D {
			fmt.Fprintf(w, "<dir>\t%s/\n", e.N)
		} else {
			fmt.Fprintf(w, "%d\t%s\n", e.Sz, e.N)
		}
	}
}

// readDirEntries 统一清单逻辑：目录优先按名排序；默认隐藏点文件
// （.mp-part-* 续传暂存永远不出现——那是协议内部状态，见 handlePut 的断点续传）
func readDirEntries(fsPath string, dots bool) ([]Entry, error) {
	dirents, err := os.ReadDir(fsPath)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(dirents))
	for _, de := range dirents {
		if !dots && strings.HasPrefix(de.Name(), ".") {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue // 竞态：列目录期间被删掉，跳过即可（copyparty 对目录竞态的态度相同）
		}
		entries = append(entries, Entry{N: de.Name(), Sz: fi.Size(), Mt: fi.ModTime().Unix(), D: de.IsDir()})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].D != entries[j].D {
			return entries[i].D
		}
		return entries[i].N < entries[j].N
	})
	return entries, nil
}

// streamTar：?tar / ?tar=gz —— 目录流式打包下载（copyparty 的 ?tar 对应物）。
// 边遍历边写 socket，不落临时文件；遍历期间被删的文件跳过（与清单同策略）。
func (s *Server) streamTar(w http.ResponseWriter, r *http.Request, fsPath string, gz bool) {
	name := filepath.Base(fsPath) + ".tar"
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	w.Header().Set("Content-Disposition", cd)
	w.Header().Set("Content-Type", "application/x-tar")

	dst := io.Writer(w)
	if gz {
		w.Header().Set("Content-Encoding", "gzip")
		gzw := gzip.NewWriter(w)
		defer gzw.Close()
		dst = gzw
	}
	tw := tar.NewWriter(dst)
	defer tw.Close()

	root := filepath.Clean(fsPath)
	// 遍历错误不可挽回（响应头已发出，流只能截断）——与清单同策略：跳过竞态文件继续
	filepath.WalkDir(root, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return nil // 竞态跳过
		}
		if strings.HasPrefix(de.Name(), ".mp-part-") {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		arc := filepath.ToSlash(rel)
		if arc == "." {
			return nil // 根目录本身不需要条目，"everything below URL"
		}

		if de.IsDir() {
			tw.WriteHeader(&tar.Header{Name: arc + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: time.Now()})
			return nil
		}
		fi, err := de.Info()
		if err != nil {
			return nil
		}
		if !fi.Mode().IsRegular() {
			return nil // 符号链接等特殊文件跳过，保持打包内容可预测
		}
		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return nil
		}
		hdr.Name = arc
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}

// handlePut：三种上传模式 ——
//   1. 带 Content-Range: bytes s-e/total 头 → 分块断点续传（resumePut）
//   2. ?apnd                                → 追加到已有文件（copyparty 的 ?apnd 对应物）
//   3. 默认                                 → 整文件替换（tmp+原子 rename）
// 共同点：流式落盘、中途断开不留残件（续传模式例外：残件就是要续传的状态本身）
func (s *Server) handlePut(w http.ResponseWriter, r *http.Request, v *Vol, user, rest string) {
	if !v.allows(user) {
		s.authFail(w, r)
		return
	}
	if !v.hasPerm('w') {
		http.Error(w, "403 no write permission", 403)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/") {
		http.Error(w, "409 PUT 需要带文件名", 409)
		return
	}

	fsPath := safeJoin(v.Root, rest)
	if fi, err := os.Stat(fsPath); err == nil && fi.IsDir() {
		http.Error(w, "409 目标是已存在的目录", 409)
		return
	}

	if cr := r.Header.Get("Content-Range"); cr != "" {
		s.resumePut(w, r, fsPath, cr)
		return
	}

	// 上传可在 URL 里带上不存在的父目录，自动创建（copyparty PUT 同行为）
	if err := os.MkdirAll(path.Dir(fsPath), 0o755); err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}

	// ?apnd —— 追加模式：服务器不断开已有内容，新字节接到文件尾。
	// 配合客户端自己分块，就是最朴素的续传；Content-Range 版则是服务端托管断点。
	if r.URL.Query().Has("apnd") {
		f, err := os.OpenFile(fsPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			http.Error(w, "500 "+err.Error(), 500)
			return
		}
		n, cerr := io.Copy(f, r.Body)
		f.Close()
		if cerr != nil {
			http.Error(w, "400 upload aborted", 400)
			return
		}
		w.Header().Set("X-Upload-Offset", strconv.FormatInt(n, 10))
		w.WriteHeader(201)
		return
	}

	tmp, err := os.CreateTemp(path.Dir(fsPath), ".mp-tmp-*")
	if err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}
	tmpName := tmp.Name()

	_, err = io.Copy(tmp, r.Body)
	cerr := tmp.Close()
	if err != nil || cerr != nil {
		os.Remove(tmpName) // 中途断开：清掉残件，不留半个文件
		http.Error(w, "400 upload aborted", 400)
		return
	}
	os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, fsPath); err != nil {
		os.Remove(tmpName)
		http.Error(w, "500 "+err.Error(), 500)
		return
	}

	w.Header().Set("Location", r.URL.Path)
	w.WriteHeader(201)
}

var crRe = regexp.MustCompile(`^bytes (\d+)-(\d+)/(\d+)$`)

// resumePut：服务端托管的断点续传上传。
// 协议（与 copyparty 的 up2k 是同一个思想的极简版：分块+续传点协商）：
//   PUT #1  Content-Range: bytes 0-1048575/3145728      → 写入 .mp-part-file.bin，200 + X-Upload-Offset
//   （连接在这里断掉 —— 这就是"断点"）
//   GET     ?offset                                     → 200 + X-Upload-Offset: 1048576（客户端从这里继续）
//   PUT #2  Content-Range: bytes 1048576-3145727/3145728 → 起点必须等于暂存大小，否则 409 + 当前偏移
//   收尾块（end+1 == total）                            → 暂存原子 rename 成品，201
// 暂存文件带 .mp-part- 前缀：不出现在清单里、不影响并发的正常下载。
func (s *Server) resumePut(w http.ResponseWriter, r *http.Request, fsPath, cr string) {
	m := crRe.FindStringSubmatch(cr)
	if m == nil {
		http.Error(w, "400 Content-Range 必须是 bytes s-e/total（不支持 */total，客户端需知道总大小）", 400)
		return
	}
	start, _ := strconv.ParseInt(m[1], 10, 64)
	end, _ := strconv.ParseInt(m[2], 10, 64)
	total, _ := strconv.ParseInt(m[3], 10, 64)
	if end < start || end >= total {
		http.Error(w, "400 非法的 Content-Range 范围", 400)
		return
	}

	part := partPathFor(fsPath)
	if start > 0 {
		pfi, err := os.Stat(part)
		if err != nil || pfi.Size() != start {
			// 断点对不上：告诉客户端真实偏移，让它重传正确的块
			have := int64(0)
			if err == nil {
				have = pfi.Size()
			}
			w.Header().Set("X-Upload-Offset", strconv.FormatInt(have, 10))
			http.Error(w, "409 偏移不匹配，请从 X-Upload-Offset 处续传", 409)
			return
		}
	} else {
		os.Remove(part) // start=0 = 重开续传会话，旧暂存作废
	}

	if err := os.MkdirAll(path.Dir(part), 0o755); err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}
	n, werr := io.Copy(f, r.Body)
	f.Close()
	if werr != nil {
		// 关键差异：这里【不】删除暂存 —— 残件正是下次续传的起点
		http.Error(w, "400 chunk interrupted, resume later via ?offset", 400)
		return
	}

	cur := start + n
	if cur == total {
		// 收尾：原子转正。正在进行的下载永远看不到半成品。
		if err := os.Rename(part, fsPath); err != nil {
			http.Error(w, "500 "+err.Error(), 500)
			return
		}
		w.Header().Set("Location", r.URL.Path)
		w.WriteHeader(201)
		return
	}
	w.Header().Set("X-Upload-Offset", strconv.FormatInt(cur, 10))
	w.WriteHeader(200)
}

// partPathFor：逻辑文件名 → 续传暂存路径（同目录下的隐藏文件）
func partPathFor(fsPath string) string {
	return path.Dir(fsPath) + "/.mp-part-" + path.Base(fsPath)
}

// handleDelete：递归删除，需要独立的 d 权限位（copyparty 的 rm 权限同理单列）。
// ?abort=1 —— 只清除续传暂存(.mp-part-*)，成品不受影响；算写操作，w 权限即可。
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request, v *Vol, user, rest string) {
	if !v.allows(user) {
		s.authFail(w, r)
		return
	}
	if r.URL.Query().Has("abort") {
		if !v.hasPerm('w') {
			http.Error(w, "403 no write permission", 403)
			return
		}
		if err := os.Remove(partPathFor(safeJoin(v.Root, rest))); err != nil && !os.IsNotExist(err) {
			http.Error(w, "500 "+err.Error(), 500)
			return
		}
		w.WriteHeader(204)
		return
	}
	if !v.hasPerm('d') {
		http.Error(w, "403 no delete permission", 403)
		return
	}
	fsPath := safeJoin(v.Root, rest)
	if fsPath == v.Root {
		http.Error(w, "403 refusing to delete volume root", 403)
		return
	}
	if err := os.RemoveAll(fsPath); err != nil {
		http.Error(w, "500 "+err.Error(), 500)
		return
	}
	w.WriteHeader(204)
}

// handlePost：写操作第二入口（对应 copyparty 用 POST ?copy/?move/?delete 的风格，
// 某些代理/客户端不支持 DELETE 方法时的等价通道）
//   POST <dir>?mkdir=name      新建目录
//   POST <src>?copy=/dst/path  复制文件/目录到卷内路径
//   POST <src>?move=/dst/path  移动/改名（跨设备自动降级为复制+删除）
//   POST <res>?delete          递归删除（= DELETE 方法）
func (s *Server) handlePost(w http.ResponseWriter, r *http.Request, v *Vol, user, rest string) {
	if !v.allows(user) {
		s.authFail(w, r)
		return
	}
	q := r.URL.Query()

	switch {
	case q.Has("mkdir"):
		if !v.hasPerm('w') {
			http.Error(w, "403 no write permission", 403)
			return
		}
		name := path.Base("/" + q.Get("mkdir")) // 只取末段，防路径注入
		if name == "" || name == "." || name == "/" {
			http.Error(w, "400 mkdir 需要目录名", 400)
			return
		}
		parent := safeJoin(v.Root, rest)
		if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
			http.Error(w, "404 父目录不存在", 404)
			return
		}
		if err := os.MkdirAll(path.Join(parent, name), 0o755); err != nil {
			http.Error(w, "500 "+err.Error(), 500)
			return
		}
		w.WriteHeader(201)

	case q.Has("copy") || q.Has("move"):
		if !v.hasPerm('w') || !v.hasPerm('r') {
			http.Error(w, "403 need rw permission", 403)
			return
		}
		src := safeJoin(v.Root, rest)
		if _, err := os.Stat(src); err != nil {
			http.Error(w, "404 source not found", 404)
			return
		}
		dst := safeJoin(v.Root, q.Get("copy"))
		if q.Has("move") {
			dst = safeJoin(v.Root, q.Get("move"))
		}
		if dst == v.Root || strings.HasPrefix(dst, v.Root+"/") == false {
			http.Error(w, "400 目标必须在本卷内", 400)
			return
		}
		if fi, err := os.Stat(dst); err == nil && fi.IsDir() && !isWithin(src, dst) {
			dst = path.Join(dst, path.Base(src)) // 目标是目录 → 放进去（mv 的习惯语义）
		}
		if err := os.MkdirAll(path.Dir(dst), 0o755); err != nil {
			http.Error(w, "500 "+err.Error(), 500)
			return
		}
		if q.Has("move") {
			if err := os.Rename(src, dst); err != nil {
				// 跨设备 rename 会失败（EXDEV）：降级为复制+删除
				if err := recursiveCopy(src, dst); err != nil {
					http.Error(w, "500 "+err.Error(), 500)
					return
				}
				os.RemoveAll(src)
			}
		} else {
			if err := recursiveCopy(src, dst); err != nil {
				http.Error(w, "500 "+err.Error(), 500)
				return
			}
		}
		w.Header().Set("Location", "/"+v.Alias+strings.TrimPrefix(strings.TrimPrefix(dst, v.Root), "/"))
		w.WriteHeader(201)

	case q.Has("delete"):
		s.handleDelete(w, r, v, user, rest)

	default:
		http.Error(w, "400 POST 需要 ?mkdir/?copy/?move/?delete 之一（见 API.md）", 400)
	}
}

// isWithin：p 是否在 dir 之内（防止把目录复制进自己的子树造成无限递归）
func isWithin(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// recursiveCopy：文件或目录的递归复制（?copy 的实现）。模式粗粒度：目录 755 / 文件 644。
func recursiveCopy(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	}
	return filepath.WalkDir(src, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := path.Join(dst, filepath.ToSlash(rel))
		if de.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !de.Type().IsRegular() {
			return nil // 跳过符号链接等，与 ?tar 同策略
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}
