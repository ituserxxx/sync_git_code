package syncjob

import (
	"sync"
	"time"
)

// LogLine 一行任务日志。
type LogLine struct {
	Seq   int64  `json:"seq"`
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// LogStore 支持历史回溯 + 实时订阅的环形日志缓冲。
type LogStore struct {
	mu     sync.Mutex
	lines  []LogLine
	seq    int64
	max    int
	subs   map[chan LogLine]struct{}
	closed bool
}

// NewLogStore 创建日志缓冲，max 为保留的最大行数。
func NewLogStore(max int) *LogStore {
	if max <= 0 {
		max = 5000
	}
	return &LogStore{
		max:  max,
		subs: make(map[chan LogLine]struct{}),
	}
}

// Add 追加一行日志并广播给订阅者。
func (s *LogStore) Add(level, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.seq++
	line := LogLine{
		Seq:   s.seq,
		Time:  time.Now().Format("15:04:05"),
		Level: level,
		Text:  text,
	}
	s.lines = append(s.lines, line)
	if len(s.lines) > s.max {
		drop := len(s.lines) - s.max
		s.lines = append([]LogLine(nil), s.lines[drop:]...)
	}
	subs := make([]chan LogLine, 0, len(s.subs))
	for ch := range s.subs {
		subs = append(subs, ch)
	}
	s.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- line:
		default: // 订阅者过慢，丢弃该行，不阻塞任务
		}
	}
}

// Follow 返回 seq 之后的历史日志，并订阅后续日志。
func (s *LogStore) Follow(from int64) (hist []LogLine, ch chan LogLine, cancel func()) {
	ch = make(chan LogLine, 512)

	s.mu.Lock()
	for _, l := range s.lines {
		if l.Seq > from {
			hist = append(hist, l)
		}
	}
	if s.closed {
		s.mu.Unlock()
		close(ch)
		return hist, ch, func() {}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()

	var once sync.Once
	cancel = func() {
		once.Do(func() {
			s.mu.Lock()
			if _, ok := s.subs[ch]; ok {
				delete(s.subs, ch)
				close(ch)
			}
			s.mu.Unlock()
		})
	}
	return hist, ch, cancel
}

// Close 关闭日志流，通知所有订阅者结束。
func (s *LogStore) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	chans := make([]chan LogLine, 0, len(s.subs))
	for ch := range s.subs {
		chans = append(chans, ch)
		delete(s.subs, ch)
	}
	s.mu.Unlock()

	for _, ch := range chans {
		close(ch)
	}
}

// Trim 只保留最近 n 行（用于回收成功任务的日志内存）。
func (s *LogStore) Trim(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) > n {
		s.lines = append([]LogLine(nil), s.lines[len(s.lines)-n:]...)
	}
}

// Snapshot 返回最近 n 行日志的副本。
func (s *LogStore) Snapshot(n int) []LogLine {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 || len(s.lines) <= n {
		return append([]LogLine(nil), s.lines...)
	}
	return append([]LogLine(nil), s.lines[len(s.lines)-n:]...)
}

// Restore 用持久化的日志恢复缓冲（仅启动时调用）。
func (s *LogStore) Restore(lines []LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append([]LogLine(nil), lines...)
	if len(s.lines) > 0 {
		s.seq = s.lines[len(s.lines)-1].Seq
	}
}
