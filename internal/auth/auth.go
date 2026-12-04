package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

// Manager 维护基于内存的登录会话。
type Manager struct {
	password string
	ttl      time.Duration

	mu       sync.Mutex
	sessions map[string]time.Time
}

// New 创建会话管理器。
func New(password string, ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &Manager{
		password: password,
		ttl:      ttl,
		sessions: make(map[string]time.Time),
	}
}

// Check 常量时间比较密码。
func (m *Manager) Check(pw string) bool {
	if m.password == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(pw), []byte(m.password)) == 1
}

// NewSession 生成会话令牌。
func (m *Manager) NewSession() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// 极端情况下退化为时间戳，仍然保证唯一性
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	token := hex.EncodeToString(buf)

	m.mu.Lock()
	m.gcLocked()
	m.sessions[token] = time.Now().Add(m.ttl)
	m.mu.Unlock()
	return token
}

// Valid 校验令牌是否有效。
func (m *Manager) Valid(token string) bool {
	if token == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.sessions[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(m.sessions, token)
		return false
	}
	return true
}

// Drop 注销令牌。
func (m *Manager) Drop(token string) {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func (m *Manager) gcLocked() {
	now := time.Now()
	for k, exp := range m.sessions {
		if now.After(exp) {
			delete(m.sessions, k)
		}
	}
}
