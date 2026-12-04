package syncjob

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// Status 任务状态。
type Status string

const (
	StatusQueued      Status = "queued"      // 排队中
	StatusRunning     Status = "running"     // 执行中
	StatusSuccess     Status = "success"     // 成功
	StatusFailed      Status = "failed"      // 失败
	StatusCanceled    Status = "canceled"    // 已取消
	StatusInterrupted Status = "interrupted" // 服务重启导致中断
)

// RepoType 仓库平台类型（仅用于界面提示，同步逻辑一致）。
type RepoType string

const (
	TypeGitea   RepoType = "gitea"
	TypeGitLab  RepoType = "gitlab"
	TypeGitHub  RepoType = "github"
	TypeGeneric RepoType = "generic"
)

// RepoSpec 仓库描述（不含密码）。
type RepoSpec struct {
	Type     RepoType `json:"type"`
	URL      string   `json:"url"`
	Username string   `json:"username"`
}

// Options 同步选项。
type Options struct {
	Mirror   bool `json:"mirror"`   // 完全镜像：删除目标上多余的引用
	Force    bool `json:"force"`    // 强制推送，覆盖目标已有历史
	LFS      bool `json:"lfs"`      // 同步 Git LFS 对象
	Tags     bool `json:"tags"`     // 同步标签
	Notes    bool `json:"notes"`    // 同步 git notes
	UseCache bool `json:"useCache"` // 复用本地镜像缓存做增量同步
}

// Stats 引用统计。
type Stats struct {
	Branches int `json:"branches"`
	Tags     int `json:"tags"`
	Notes    int `json:"notes"`
	Others   int `json:"others"`
}

// CreateRequest 创建任务请求。
type CreateRequest struct {
	Source         RepoSpec `json:"source"`
	SourcePassword string   `json:"sourcePassword"`
	Target         RepoSpec `json:"target"`
	TargetPassword string   `json:"targetPassword"`
	Options        Options  `json:"options"`
}

// JobView 对外暴露的任务快照。
type JobView struct {
	ID         string     `json:"id"`
	Status     Status     `json:"status"`
	Stage      string     `json:"stage"`
	Progress   int        `json:"progress"`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	DurationMs int64      `json:"durationMs"`
	Source     RepoSpec   `json:"source"`
	Target     RepoSpec   `json:"target"`
	Options    Options    `json:"options"`
	Stats      Stats      `json:"stats"`
	Error      string     `json:"error"`
}

// Job 一次同步任务。
type Job struct {
	Logs *LogStore `json:"-"`

	mu         sync.Mutex
	id         string
	status     Status
	stage      string
	progress   int
	createdAt  time.Time
	startedAt  *time.Time
	finishedAt *time.Time
	source     RepoSpec
	target     RepoSpec
	options    Options
	stats      Stats
	errMsg     string

	ctx    context.Context
	cancel context.CancelFunc
	srcPwd string
	dstPwd string
}

func newID() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return time.Now().Format("20060102150405")
	}
	return hex.EncodeToString(buf)
}

// newJob 由请求构造任务对象。
func newJob(req CreateRequest) *Job {
	ctx, cancel := context.WithCancel(context.Background())
	return &Job{
		Logs:      NewLogStore(4000),
		id:        newID(),
		status:    StatusQueued,
		stage:     "排队中",
		createdAt: time.Now(),
		source:    req.Source,
		target:    req.Target,
		options:   req.Options,
		ctx:       ctx,
		cancel:    cancel,
		srcPwd:    req.SourcePassword,
		dstPwd:    req.TargetPassword,
	}
}

// ID 返回任务 ID。
func (j *Job) ID() string { return j.id }

// Context 返回任务上下文。
func (j *Job) Context() context.Context { return j.ctx }

// Cancel 请求取消任务。
func (j *Job) Cancel() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == StatusSuccess || j.status == StatusFailed || j.status == StatusCanceled {
		return
	}
	j.cancel()
}

// Log 追加日志。
func (j *Job) Log(level, text string) { j.Logs.Add(level, text) }

func (j *Job) setRunning() {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	j.status = StatusRunning
	j.startedAt = &now
}

func (j *Job) setStage(name string, pct int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.stage = name
	if pct > j.progress {
		j.progress = pct
	}
}

func (j *Job) setProgress(pct int) {
	if pct > 100 {
		pct = 100
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if pct > j.progress {
		j.progress = pct
	}
}

func (j *Job) setStats(s Stats) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.stats = s
}

func (j *Job) finish(status Status, errMsg string) {
	j.mu.Lock()
	now := time.Now()
	j.status = status
	j.finishedAt = &now
	if errMsg != "" {
		j.errMsg = errMsg
	}
	if status == StatusSuccess {
		j.progress = 100
		j.stage = "同步完成"
	} else if status == StatusFailed {
		j.stage = "同步失败"
	} else if status == StatusCanceled {
		j.stage = "已取消"
	}
	j.mu.Unlock()

	// 失败原因同时写入日志，方便在日志面板直接看到
	if errMsg != "" {
		j.Logs.Add("error", errMsg)
	}
	// 成功任务无需保留全部日志，回收内存；失败/取消的任务保留完整日志便于排查
	if status == StatusSuccess {
		j.Logs.Trim(400)
	}
	j.Logs.Close()
}

// Snapshot 生成只读快照。
func (j *Job) Snapshot() JobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := JobView{
		ID:         j.id,
		Status:     j.status,
		Stage:      j.stage,
		Progress:   j.progress,
		CreatedAt:  j.createdAt,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		Source:     j.source,
		Target:     j.target,
		Options:    j.options,
		Stats:      j.stats,
		Error:      j.errMsg,
	}
	if j.startedAt != nil {
		end := time.Now()
		if j.finishedAt != nil {
			end = *j.finishedAt
		}
		v.DurationMs = end.Sub(*j.startedAt).Milliseconds()
	}
	return v
}

// restore 用持久化快照恢复任务（服务重启后使用）。
func restore(v JobView, logs []LogLine) *Job {
	ctx, cancel := context.WithCancel(context.Background())
	j := &Job{
		Logs:       NewLogStore(4000),
		id:         v.ID,
		status:     v.Status,
		stage:      v.Stage,
		progress:   v.Progress,
		createdAt:  v.CreatedAt,
		startedAt:  v.StartedAt,
		finishedAt: v.FinishedAt,
		source:     v.Source,
		target:     v.Target,
		options:    v.Options,
		stats:      v.Stats,
		errMsg:     v.Error,
		ctx:        ctx,
		cancel:     cancel,
	}
	j.Logs.Restore(logs)
	// 重启前仍在执行的任务一律标记为中断
	if j.status == StatusRunning || j.status == StatusQueued {
		j.status = StatusInterrupted
		j.stage = "服务重启，任务中断"
		now := time.Now()
		j.finishedAt = &now
		j.Logs.Add("warn", "服务重启，该任务已中断")
	}
	j.Logs.Close()
	return j
}
