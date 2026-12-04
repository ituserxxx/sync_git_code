package gitrun

import (
	"strings"
	"sync"
)

// streamWriter 把子进程的字节流按行（\n 或 \r）切分后回调。
// git 的进度输出使用 \r 原地刷新，这里同样当作行分隔符处理。
type streamWriter struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func newStreamWriter(fn func(string)) *streamWriter {
	return &streamWriter{fn: fn}
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.buf = append(w.buf, p...)
	for {
		idx := -1
		for i, b := range w.buf {
			if b == '\n' || b == '\r' {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		line := string(w.buf[:idx])
		sep := 1
		if w.buf[idx] == '\r' && idx+1 < len(w.buf) && w.buf[idx+1] == '\n' {
			sep = 2
		}
		w.buf = w.buf[idx+sep:]
		if s := strings.TrimSpace(line); s != "" {
			w.fn(s)
		}
	}

	// 防御：单行超长时截断，避免缓冲区无限增长
	if len(w.buf) > 64*1024 {
		line := string(w.buf[:64*1024])
		w.buf = w.buf[64*1024:]
		w.fn(strings.TrimSpace(line) + " …")
	}
	return len(p), nil
}

// Flush 输出残留内容。
func (w *streamWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := strings.TrimSpace(string(w.buf)); s != "" {
		w.fn(s)
	}
	w.buf = nil
}
