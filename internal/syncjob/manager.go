package syncjob

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"syncgit/internal/gitrun"
)

// maxJobs 内存与磁盘中最多保留的任务数量。
const maxJobs = 120

// queueSize 等待队列容量，超出后拒绝新任务。
const queueSize = 512

// Manager 任务管理器：创建、排队、执行、持久化。
type Manager struct {
	dataDir string
	gitBin  string
	sem     chan struct{}

	// queue 是 FIFO 等待队列：dispatch 按入队顺序分配并发槽位
	queue chan *Job

	persistMu sync.Mutex

	mu        sync.RWMutex
	jobs      map[string]*Job
	order     []string // 新任务在前
	repoLocks sync.Map // 缓存仓库互斥：同一源仓库的并发任务串行执行
}

// NewManager 创建管理器并载入历史任务。
func NewManager(dataDir, gitBin string, maxConcurrent int) *Manager {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	m := &Manager{
		dataDir: dataDir,
		gitBin:  gitBin,
		sem:     make(chan struct{}, maxConcurrent),
		queue:   make(chan *Job, queueSize),
		jobs:    make(map[string]*Job),
	}
	_ = os.MkdirAll(filepath.Join(dataDir, "cache"), 0o755)
	_ = os.MkdirAll(filepath.Join(dataDir, "work"), 0o755)
	m.load()
	go m.dispatch()
	return m
}

// DataDir 返回数据目录。
func (m *Manager) DataDir() string { return m.dataDir }

// GitBin 返回 git 可执行文件路径。
func (m *Manager) GitBin() string { return m.gitBin }

// BatchError 批量创建时的单条错误。
type BatchError struct {
	Index int    `json:"index"`
	Error string `json:"error"`
}

// BatchResult 批量创建结果。
type BatchResult struct {
	Jobs   []JobView    `json:"jobs"`
	Errors []BatchError `json:"errors"`
}

// Create 创建并排队一个同步任务。
func (m *Manager) Create(req CreateRequest) (JobView, error) {
	return m.create(req, true)
}

// CreateBatch 批量创建任务，按数组顺序排队执行。
func (m *Manager) CreateBatch(reqs []CreateRequest) BatchResult {
	res := BatchResult{Jobs: make([]JobView, 0, len(reqs))}
	for i, req := range reqs {
		view, err := m.create(req, false)
		if err != nil {
			res.Errors = append(res.Errors, BatchError{Index: i, Error: err.Error()})
			continue
		}
		res.Jobs = append(res.Jobs, view)
	}
	if len(res.Jobs) > 0 {
		m.persist()
	}
	return res
}

func (m *Manager) create(req CreateRequest, doPersist bool) (JobView, error) {
	req.Source.URL = strings.TrimSpace(req.Source.URL)
	req.Target.URL = strings.TrimSpace(req.Target.URL)
	req.Source.Username = strings.TrimSpace(req.Source.Username)
	req.Target.Username = strings.TrimSpace(req.Target.Username)

	if err := gitrun.NormalizeRepoURL(req.Source.URL); err != nil {
		return JobView{}, errors.New("源仓库：" + err.Error())
	}
	if err := gitrun.NormalizeRepoURL(req.Target.URL); err != nil {
		return JobView{}, errors.New("目标仓库：" + err.Error())
	}
	if strings.EqualFold(gitrun.CleanURL(req.Source.URL), gitrun.CleanURL(req.Target.URL)) {
		return JobView{}, errors.New("源仓库与目标仓库地址相同，无需同步")
	}

	j := newJob(req)
	m.mu.Lock()
	m.jobs[j.id] = j
	m.order = append([]string{j.id}, m.order...)
	m.trimLocked()
	m.mu.Unlock()

	m.enqueue(j)
	if doPersist {
		m.persist()
	}
	return j.Snapshot(), nil
}

// enqueue 把任务放入 FIFO 队列。
func (m *Manager) enqueue(j *Job) {
	select {
	case m.queue <- j:
	default:
		j.Log("error", "排队任务过多，任务被拒绝")
		j.finish(StatusFailed, "排队任务过多，请等待当前任务完成后再试")
	}
}

// List 返回全部任务快照（新的在前）。
func (m *Manager) List() []JobView {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	jobs := make(map[string]*Job, len(m.jobs))
	for k, v := range m.jobs {
		jobs[k] = v
	}
	m.mu.RUnlock()

	out := make([]JobView, 0, len(order))
	for _, id := range order {
		if j, ok := jobs[id]; ok {
			out = append(out, j.Snapshot())
		}
	}
	return out
}

// Get 按 ID 取任务。
func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	return j, ok
}

// Cancel 取消任务。
func (m *Manager) Cancel(id string) error {
	j, ok := m.Get(id)
	if !ok {
		return errors.New("任务不存在")
	}
	j.Log("warn", "收到取消请求，正在终止 git 进程…")
	j.Cancel()
	return nil
}

// dispatch 从 FIFO 队列取任务，拿到并发槽位后启动执行。
// 这里串行等待 sem，保证任务的开始顺序与入队顺序一致。
func (m *Manager) dispatch() {
	for j := range m.queue {
		m.sem <- struct{}{}
		go m.run(j)
	}
}

// run 执行单个任务，结束后释放并发槽位并持久化。
func (m *Manager) run(j *Job) {
	defer func() { <-m.sem }()

	defer func() {
		if r := recover(); r != nil {
			j.Log("error", "内部错误："+toStr(r))
			j.finish(StatusFailed, "内部错误："+toStr(r))
		}
		m.persist()
	}()

	// 排队期间可能被取消
	if j.Context().Err() != nil {
		j.Log("warn", "任务在排队时被取消")
		j.finish(StatusCanceled, "")
		return
	}
	m.execute(j)
}

// lockRepo 对同一个缓存仓库加互斥锁，避免并发任务互相破坏。
func (m *Manager) lockRepo(key string) func() {
	v, _ := m.repoLocks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if e, ok := v.(error); ok {
		return e.Error()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "unknown"
	}
	return string(b)
}

// trimLocked 裁剪超出上限的旧任务（不裁剪运行中的任务）。
func (m *Manager) trimLocked() {
	for len(m.order) > maxJobs {
		last := m.order[len(m.order)-1]
		if j, ok := m.jobs[last]; ok {
			st := j.Snapshot().Status
			if st == StatusRunning || st == StatusQueued {
				break
			}
			delete(m.jobs, last)
		}
		m.order = m.order[:len(m.order)-1]
	}
}

type persistFile struct {
	Version int          `json:"version"`
	Jobs    []persistJob `json:"jobs"`
}

type persistJob struct {
	JobView
	Logs []LogLine `json:"logs"`
}

// persist 把任务列表原子写入磁盘。
func (m *Manager) persist() {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()

	m.mu.RLock()
	jobs := make([]*Job, 0, len(m.order))
	for _, id := range m.order {
		if j, ok := m.jobs[id]; ok {
			jobs = append(jobs, j)
		}
	}
	m.mu.RUnlock()

	pf := persistFile{Version: 1}
	for _, j := range jobs {
		pf.Jobs = append(pf.Jobs, persistJob{
			JobView: j.Snapshot(),
			Logs:    j.Logs.Snapshot(200),
		})
	}

	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(m.dataDir, "jobs.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// load 读取历史任务。
func (m *Manager) load() {
	data, err := os.ReadFile(filepath.Join(m.dataDir, "jobs.json"))
	if err != nil {
		return
	}
	var pf persistFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return
	}
	for i := range pf.Jobs {
		pj := pf.Jobs[i]
		if pj.ID == "" {
			continue
		}
		j := restore(pj.JobView, pj.Logs)
		m.jobs[j.id] = j
		m.order = append(m.order, j.id)
	}
}
