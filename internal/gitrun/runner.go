// Package gitrun 封装 git 命令调用：流式输出、敏感信息脱敏、进程组取消。
package gitrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runner 执行 git 命令并把输出按行回调。
type Runner struct {
	Bin    string
	OnLine func(level, text string)

	mu      sync.RWMutex
	secrets []string
	tail    []string
}

// New 创建 Runner。
func New(bin string) *Runner {
	if strings.TrimSpace(bin) == "" {
		bin = "git"
	}
	return &Runner{Bin: bin}
}

// AddSecret 注册需要在日志中脱敏的字符串。
func (r *Runner) AddSecret(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 3 {
			continue
		}
		dup := false
		for _, s := range r.secrets {
			if s == v {
				dup = true
				break
			}
		}
		if !dup {
			r.secrets = append(r.secrets, v)
		}
	}
	// 长串优先替换，避免部分替换导致残留
	sort.Slice(r.secrets, func(i, j int) bool { return len(r.secrets[i]) > len(r.secrets[j]) })
}

// Redact 替换敏感信息。
func (r *Runner) Redact(s string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, sec := range r.secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

// Run 执行命令并把输出流式写入 OnLine。
func (r *Runner) Run(ctx context.Context, dir string, args ...string) error {
	_, err := r.run(ctx, dir, args, true)
	return err
}

// Output 执行命令并返回合并输出（不流式回调），用于解析结果。
func (r *Runner) Output(ctx context.Context, dir string, args ...string) (string, error) {
	return r.run(ctx, dir, args, false)
}

func (r *Runner) run(ctx context.Context, dir string, args []string, stream bool) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}

	cmd := exec.CommandContext(ctx, r.Bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0", // 禁止等待终端输入，避免任务卡死
		"LC_ALL=C",
		"LANG=C",
	)
	// 自行杀掉整个进程组（git 会 fork 出 remote-https 等子进程）
	prepareCmd(cmd)
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	cmd.WaitDelay = 10 * time.Second

	if r.OnLine != nil && stream {
		r.emit("cmd", "$ git "+strings.Join(args, " "))
	}

	if !stream {
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		return buf.String(), err
	}

	w := newStreamWriter(func(line string) { r.emit("", line) })
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()
	return "", err
}

// emit 记录输出行，level 为空时自动推断。
func (r *Runner) emit(level, line string) {
	if r.OnLine == nil {
		return
	}
	line = r.Redact(strings.TrimRight(line, " \t"))
	if strings.TrimSpace(line) == "" {
		return
	}
	if level == "" {
		level = guessLevel(line)
	}
	r.remember(line)
	r.OnLine(level, line)
}

// remember 保留最近若干行输出，便于失败时提取原因。
func (r *Runner) remember(line string) {
	r.mu.Lock()
	r.tail = append(r.tail, line)
	if len(r.tail) > 80 {
		r.tail = append([]string(nil), r.tail[len(r.tail)-80:]...)
	}
	r.mu.Unlock()
}

// Tail 返回最近的输出（已脱敏）。
func (r *Runner) Tail() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return strings.Join(r.tail, "\n")
}

func guessLevel(line string) string {
	low := strings.ToLower(line)
	switch {
	case strings.Contains(low, "fatal:"),
		strings.Contains(low, "error:"),
		strings.Contains(low, "authentication failed"),
		strings.Contains(low, "permission denied"),
		strings.Contains(low, "could not read username"),
		strings.Contains(low, "returned error: 40"):
		return "error"
	case strings.Contains(low, "warning:"),
		strings.Contains(low, "rejected"),
		strings.Contains(low, "denied"):
		return "warn"
	}
	return "info"
}

// DescribeError 把 exec 错误转换为更可读的信息。
func DescribeError(err error, output string) string {
	if err == nil {
		return ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		msg := strings.TrimSpace(output)
		if msg == "" {
			msg = exitErr.Error()
		}
		return firstMeaningfulLine(msg, exitErr.ExitCode())
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "未找到 git 可执行文件，请先安装 git 或通过 GIT_BIN 指定路径"
	}
	return err.Error()
}

func firstMeaningfulLine(msg string, code int) string {
	lines := strings.Split(msg, "\n")
	best := ""
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		low := strings.ToLower(l)
		if strings.Contains(low, "fatal:") || strings.Contains(low, "error:") {
			return l
		}
		if best == "" {
			best = l
		}
	}
	if best == "" {
		best = fmt.Sprintf("git 退出码 %d", code)
	}
	return best
}
