package gitrun

import (
	"fmt"
	"net/url"
	"strings"
)

// Credential 仓库访问凭据。
type Credential struct {
	Username string
	Password string // 密码或访问令牌
}

// AuthURL 把凭据注入 http(s) 仓库地址。
// - 未提供凭据时原样返回（保留用户粘贴的 URL 中已有的 userinfo）
// - ssh / 本地路径等非 http(s) 地址不做处理
func AuthURL(raw string, c Credential) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	if c.Username == "" && c.Password == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return raw
	}
	if c.Password == "" {
		u.User = url.User(c.Username)
	} else {
		u.User = url.UserPassword(c.Username, c.Password)
	}
	return u.String()
}

// CleanURL 去掉 URL 中的凭据，用于写入磁盘配置。
func CleanURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	if u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// RepoName 从仓库地址中提取 owner/repo 形式的短名，用于界面展示。
func RepoName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSuffix(raw, "/")
	raw = strings.TrimSuffix(raw, ".git")

	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		return strings.TrimPrefix(u.Path, "/")
	}
	// scp 形式 git@host:owner/repo
	if i := strings.Index(raw, "@"); i >= 0 {
		if j := strings.Index(raw[i:], ":"); j >= 0 {
			return strings.TrimPrefix(raw[i+j+1:], "/")
		}
	}
	return raw
}

// MaskURL 生成用于界面展示的脱敏地址。
func MaskURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return raw
	}
	u.User = url.UserPassword(u.User.Username(), "***")
	return u.String()
}

// NormalizeRepoURL 简单校验仓库地址是否可用。
func NormalizeRepoURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("仓库地址不能为空")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("仓库地址不能包含空白字符")
	}
	if strings.HasPrefix(raw, "-") {
		return fmt.Errorf("仓库地址不合法")
	}
	return nil
}
