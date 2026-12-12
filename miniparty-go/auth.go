package main

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// Sessions：内存会话表。
// 对应 copyparty 的 session cookie 体系（明文 http 用 cppwd、https 用 cppws）的极简版：
//   - 令牌 256bit crypto/rand，base64url，不可预测
//   - 内存存储，重启即全员下线（copyparty 可持久化，见 API.md 差异表）
//   - 过期惰性删除 + 签发时批量回收
type Sessions struct {
	mu     sync.Mutex
	m      map[string]*sessEntry
	life   time.Duration
	lastGC time.Time
}

type sessEntry struct {
	user string
	exp  time.Time
}

func NewSessions(life time.Duration) *Sessions {
	return &Sessions{m: map[string]*sessEntry{}, life: life, lastGC: time.Now()}
}

// New 签发新会话，返回令牌。
func (s *Sessions) New(user string) string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用: " + err.Error()) // 系统熵源故障属于不可运行状态
	}
	tok := base64.RawURLEncoding.EncodeToString(b)

	now := time.Now()
	s.mu.Lock()
	if now.Sub(s.lastGC) > s.life/2 || len(s.m) > 8192 {
		for k, v := range s.m {
			if now.After(v.exp) {
				delete(s.m, k)
			}
		}
		s.lastGC = now
	}
	s.m[tok] = &sessEntry{user: user, exp: now.Add(s.life)}
	s.mu.Unlock()
	return tok
}

// Get 校验令牌；过期即删。
func (s *Sessions) Get(tok string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[tok]
	if !ok {
		return "", false
	}
	if time.Now().After(e.exp) {
		delete(s.m, tok)
		return "", false
	}
	return e.user, true
}

func (s *Sessions) Del(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

func (s *Sessions) Life() time.Duration { return s.life }
