package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config 运行配置，全部可通过 .env 或环境变量覆盖。
type Config struct {
	// Password 网页登录密码
	Password string
	// Port 监听端口
	Port string
	// DataDir 数据目录（缓存仓库、任务历史）
	DataDir string
	// GitBin git 可执行文件路径
	GitBin string
	// MaxConcurrent 同时执行的同步任务数
	MaxConcurrent int
}

// Load 读取 .env（当前目录优先，其次可执行文件所在目录）与环境变量。
func Load() Config {
	loadDotEnv()

	c := Config{
		Password:      env("APP_PASSWORD", "admin"),
		Port:          env("APP_PORT", "8090"),
		DataDir:       env("DATA_DIR", "data"),
		GitBin:        env("GIT_BIN", "git"),
		MaxConcurrent: envInt("MAX_CONCURRENT", 2),
	}

	if !filepath.IsAbs(c.DataDir) {
		if exe, err := os.Executable(); err == nil {
			c.DataDir = filepath.Join(filepath.Dir(exe), c.DataDir)
		}
	}
	return c
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// loadDotEnv 载入 .env 文件，不覆盖已存在的环境变量。
func loadDotEnv() {
	candidates := []string{".env"}
	if exe, err := os.Executable(); err == nil {
		alt := filepath.Join(filepath.Dir(exe), ".env")
		if abs, err2 := filepath.Abs(alt); err2 == nil {
			if cwd, err3 := filepath.Abs(".env"); err3 != nil || cwd != abs {
				candidates = append(candidates, alt)
			}
		}
	}

	for _, path := range candidates {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			eq := strings.Index(line, "=")
			if eq <= 0 {
				continue
			}
			k := strings.TrimSpace(line[:eq])
			v := strings.TrimSpace(line[eq+1:])
			if len(v) >= 2 {
				if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
					v = v[1 : len(v)-1]
				}
			}
			if _, exists := os.LookupEnv(k); !exists {
				_ = os.Setenv(k, v)
			}
		}
		_ = f.Close()
	}
}
