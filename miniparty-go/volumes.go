package main

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// Vol 对应 copyparty 的卷概念（authsrv.py 的 AuthSrv.vols）。
// 配置语法保持一致：-v 源路径:URL别名:权限:账户列表
type Vol struct {
	Root  string   // 文件系统真实路径
	Alias string   // URL 前缀（单个路径段，不能含 /）
	Perms string   // "r" "w" "d" 的组合：读/写(上传)/删
	Users []string // 允许的账户；空 = 任何人（含匿名），copyparty 同规则
}

// ParseVol 仿 authsrv.py 的卷配置解析。
func ParseVol(spec string) (*Vol, error) {
	parts := strings.SplitN(spec, ":", 4)
	if parts[0] == "" {
		return nil, fmt.Errorf("%q 需要至少一个源路径", spec)
	}
	v := &Vol{Root: parts[0]}

	if len(parts) > 1 && parts[1] != "" {
		v.Alias = parts[1]
	} else {
		v.Alias = filepath.Base(v.Root)
	}
	if strings.Contains(v.Alias, "/") || strings.HasPrefix(v.Alias, "-") {
		return nil, fmt.Errorf("别名 %q 不能包含 / 且不能以 - 开头（-/ 为内置资源保留前缀）", v.Alias)
	}

	v.Perms = "r"
	if len(parts) > 2 && parts[2] != "" {
		v.Perms = parts[2]
	}
	for _, c := range v.Perms {
		if !strings.ContainsRune("rwd", c) {
			return nil, fmt.Errorf("卷 %q 权限含非法字符 %q（只支持 r/w/d）", spec, string(c))
		}
	}
	if !strings.ContainsRune(v.Perms, 'r') {
		return nil, fmt.Errorf("卷 %q 至少需要 r 权限", spec)
	}

	if len(parts) > 3 && parts[3] != "" {
		v.Users = strings.Split(parts[3], ",")
	}
	return v, nil
}

// allows 判定某用户能否访问该卷（对应 httpcli.py 里 asrv.can_read/can_write 的卷侧判定）。
// user == "" 表示匿名。
func (v *Vol) allows(user string) bool {
	if len(v.Users) == 0 {
		return true
	}
	if user == "" {
		return false
	}
	for _, u := range v.Users {
		if u == user {
			return true
		}
	}
	return false
}

// hasPerm 检查卷权限位。
func (v *Vol) hasPerm(p byte) bool {
	return strings.IndexByte(v.Perms, p) >= 0
}

// safeJoin 把 URL 路径限制在卷根之内——对应 copyparty 的 absreal/realpath 防逃逸检查。
// 关键手法：先拼一个前导 "/" 再 Clean，任何 ".." 都会被折叠，无法越过根目录。
// 例如 Clean("/../../etc/passwd") == "/etc/passwd"，最终仍在 root 下。
func safeJoin(root, urlPath string) string {
	p := path.Clean("/" + urlPath)
	if p == "/" {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(p[1:]))
}
