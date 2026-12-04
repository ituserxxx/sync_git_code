// Package httpapi 提供 HTTP 接口与内嵌前端资源。
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"syncgit/internal/auth"
	"syncgit/internal/gitrun"
	"syncgit/internal/syncjob"
)

const sessionCookie = "syncgit_sid"

// Deps 依赖注入。
type Deps struct {
	Manager *syncjob.Manager
	Auth    *auth.Manager
	Assets  fs.FS
}

// API HTTP 处理器集合。
type API struct {
	mgr     *syncjob.Manager
	authMgr *auth.Manager
	assets  fs.FS
}

// New 构建路由。
func New(d Deps) http.Handler {
	a := &API{mgr: d.Manager, authMgr: d.Auth, assets: d.Assets}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.handleLogin)
	mux.HandleFunc("/api/logout", a.handleLogout)
	mux.HandleFunc("/api/session", a.handleSession)
	mux.HandleFunc("/api/jobs", a.requireAuth(a.handleJobs))
	mux.HandleFunc("/api/jobs/batch", a.requireAuth(a.handleBatchCreate))
	mux.HandleFunc("/api/jobs/", a.requireAuth(a.handleJobItem))
	mux.HandleFunc("/api/precheck", a.requireAuth(a.handlePrecheck))
	mux.Handle("/", a.staticHandler())

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (a *API) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(a.assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
}

func (a *API) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || !a.authMgr.Valid(c.Value) {
			writeErr(w, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		next(w, r)
	}
}

// ── 认证 ─────────────────────────────────────────────────────────

func (a *API) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !a.authMgr.Check(req.Password) {
		time.Sleep(700 * time.Millisecond) // 缓解暴力尝试
		writeErr(w, http.StatusUnauthorized, "密码不正确")
		return
	}
	token := a.authMgr.NewSession()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((24 * time.Hour).Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.authMgr.Drop(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleSession(w http.ResponseWriter, r *http.Request) {
	authed := false
	if c, err := r.Cookie(sessionCookie); err == nil && a.authMgr.Valid(c.Value) {
		authed = true
	}
	writeJSON(w, http.StatusOK, map[string]any{"authed": authed})
}

// ── 任务 ─────────────────────────────────────────────────────────

func (a *API) handleJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"jobs": a.mgr.List()})
	case http.MethodPost:
		var req syncjob.CreateRequest
		if err := readJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求格式错误")
			return
		}
		view, err := a.mgr.Create(req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, view)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handleBatchCreate 批量创建任务，按提交顺序排队。
func (a *API) handleBatchCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Items []syncjob.CreateRequest `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeErr(w, http.StatusBadRequest, "没有需要同步的仓库")
		return
	}
	if len(req.Items) > 100 {
		writeErr(w, http.StatusBadRequest, "单次最多提交 100 个仓库")
		return
	}
	writeJSON(w, http.StatusCreated, a.mgr.CreateBatch(req.Items))
}

func (a *API) handleJobItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	job, ok := a.mgr.Get(parts[0])
	if !ok {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, job.Snapshot())
		return
	}

	switch parts[1] {
	case "logs":
		a.streamLogs(w, r, job)
	case "cancel":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := a.mgr.Cancel(parts[0]); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusNotFound, "未知操作")
	}
}

// streamLogs 通过 SSE 推送任务日志：先补发历史，再实时推流。
func (a *API) streamLogs(w http.ResponseWriter, r *http.Request, job *syncjob.Job) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "当前服务不支持流式输出")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	hist, ch, cancel := job.Logs.Follow(since)
	defer cancel()

	last := since
	writeLine := func(l syncjob.LogLine) bool {
		if l.Seq <= last {
			return true
		}
		last = l.Seq
		b, err := json.Marshal(l)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		return true
	}

	for _, l := range hist {
		if !writeLine(l) {
			return
		}
	}
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case l, open := <-ch:
			if !open {
				fmt.Fprint(w, "event: end\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			if !writeLine(l) {
				return
			}
			flusher.Flush()
		}
	}
}

// ── 连接预检 ─────────────────────────────────────────────────────

type precheckReq struct {
	Side           string           `json:"side"` // source | target | both
	Source         syncjob.RepoSpec `json:"source"`
	SourcePassword string           `json:"sourcePassword"`
	Target         syncjob.RepoSpec `json:"target"`
	TargetPassword string           `json:"targetPassword"`
}

type precheckResult struct {
	OK       bool   `json:"ok"`
	Branches int    `json:"branches"`
	Tags     int    `json:"tags"`
	Head     string `json:"head"`
	Error    string `json:"error"`
}

func (a *API) handlePrecheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req precheckReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	side := req.Side
	if side == "" {
		side = "both"
	}

	resp := map[string]precheckResult{}
	if side == "source" || side == "both" {
		resp["source"] = a.checkRepo(req.Source, req.SourcePassword)
	}
	if side == "target" || side == "both" {
		resp["target"] = a.checkRepo(req.Target, req.TargetPassword)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *API) checkRepo(spec syncjob.RepoSpec, password string) precheckResult {
	res := precheckResult{}
	if err := gitrun.NormalizeRepoURL(spec.URL); err != nil {
		res.Error = err.Error()
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	authURL := gitrun.AuthURL(spec.URL, gitrun.Credential{Username: spec.Username, Password: password})
	runner := gitrun.New(a.mgr.GitBin())
	out, err := runner.Output(ctx, "", "ls-remote", "--heads", "--tags", authURL)
	if err != nil {
		res.Error = gitrun.DescribeError(err, out)
		low := strings.ToLower(out)
		switch {
		case strings.Contains(low, "authentication failed"),
			strings.Contains(low, "could not read username"),
			strings.Contains(low, "invalid credentials"),
			strings.Contains(low, "returned error: 401"),
			strings.Contains(low, "returned error: 403"):
			res.Error = "认证失败：请检查用户名/密码或访问令牌"
		case strings.Contains(low, "not found"), strings.Contains(low, "returned error: 404"):
			res.Error = "仓库不存在或无权访问"
		}
		return res
	}

	res.OK = true
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ref := fields[1]
		if strings.HasSuffix(ref, "^{}") {
			continue
		}
		switch {
		case strings.HasPrefix(ref, "refs/heads/"):
			res.Branches++
			if res.Head == "" {
				res.Head = strings.TrimPrefix(ref, "refs/heads/")
			}
		case strings.HasPrefix(ref, "refs/tags/"):
			res.Tags++
		}
	}
	return res
}

// ── 辅助 ─────────────────────────────────────────────────────────

func readJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		if err == io.EOF {
			return fmt.Errorf("请求体为空")
		}
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}
