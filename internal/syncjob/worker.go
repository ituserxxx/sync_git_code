package syncjob

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"syncgit/internal/gitrun"
)

var progressRe = regexp.MustCompile(`(?i)(counting|compressing|receiving|resolving|writing)\s+objects:\s+(\d+)%`)

// execute 执行完整的同步流程。
//
// 流程：检查环境 → 准备本地镜像仓库（克隆或增量更新）→ 整理引用 →
// 拉取 LFS 对象 → 推送到目标仓库 → 推送 LFS 对象。
func (m *Manager) execute(j *Job) {
	v := j.Snapshot()
	ctx := j.Context()
	opt := v.Options

	j.setRunning()
	j.Log("stage", "开始同步")
	j.Log("info", "源仓库  ："+gitrun.MaskURL(v.Source.URL))
	j.Log("info", "目标仓库："+gitrun.MaskURL(v.Target.URL))

	runner := gitrun.New(m.gitBin)
	srcURL := gitrun.AuthURL(v.Source.URL, gitrun.Credential{Username: v.Source.Username, Password: j.srcPwd})
	dstURL := gitrun.AuthURL(v.Target.URL, gitrun.Credential{Username: v.Target.Username, Password: j.dstPwd})
	runner.AddSecret(j.srcPwd, j.dstPwd, srcURL, dstURL)

	var lastProgressAt time.Time
	runner.OnLine = func(level, text string) {
		if phase, pct, ok := parseProgress(text); ok {
			if mapped, ok2 := mapProgress(phase, pct); ok2 {
				j.setProgress(mapped)
			}
			// 进度输出节流，避免日志被进度行淹没
			if pct < 100 && time.Since(lastProgressAt) < 1500*time.Millisecond {
				return
			}
			lastProgressAt = time.Now()
		}
		j.Log(level, text)
	}

	step := func(name string, pct int) {
		j.setStage(name, pct)
		j.Log("stage", name)
	}
	canceled := func() bool {
		if ctx.Err() != nil {
			j.Log("warn", "任务已取消")
			j.finish(StatusCanceled, "")
			return true
		}
		return false
	}

	// ── 1. 环境检查 ────────────────────────────────────────────────
	step("检查 git 环境", 3)
	if err := runner.Run(ctx, "", "version"); err != nil {
		j.finish(StatusFailed, "无法执行 git："+gitrun.DescribeError(err, runner.Tail()))
		return
	}

	// ── 2. 准备本地镜像仓库 ────────────────────────────────────────
	repoDir := filepath.Join(m.dataDir, "cache", cacheKey(v.Source.URL)+".git")
	if opt.UseCache {
		// 同一源仓库的多个任务必须串行，否则会破坏同一个镜像仓库
		unlock := m.lockRepo(repoDir)
		defer unlock()
	} else {
		repoDir = filepath.Join(m.dataDir, "work", j.ID()+".git")
		defer func() { _ = os.RemoveAll(repoDir) }()
	}

	repoReady := false
	if _, err := os.Stat(filepath.Join(repoDir, "HEAD")); err == nil {
		repoReady = true
	}

	if repoReady {
		step("增量更新本地镜像", 8)
		// 先确保配置文件里不残留凭据
		_ = runner.Run(ctx, repoDir, "remote", "set-url", "origin", gitrun.CleanURL(v.Source.URL))
		err := runner.Run(ctx, repoDir, "-c", "remote.origin.url="+srcURL, "fetch", "--prune", "--progress", "origin")
		if err != nil {
			if canceled() {
				return
			}
			j.Log("warn", "增量更新失败，改为重新完整克隆："+gitrun.DescribeError(err, runner.Tail()))
			_ = os.RemoveAll(repoDir)
			repoReady = false
		}
	}

	if !repoReady {
		step("从源仓库完整克隆（--mirror）", 8)
		// 清理可能残留的半成品目录，否则 clone 会因目录非空失败
		_ = os.RemoveAll(repoDir)
		if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
			j.finish(StatusFailed, "创建缓存目录失败："+err.Error())
			return
		}
		if err := runner.Run(ctx, "", "clone", "--mirror", "--progress", srcURL, repoDir); err != nil {
			if canceled() {
				return
			}
			j.finish(StatusFailed, describeCloneErr(err, runner.Tail()))
			return
		}
		// 克隆后立刻抹掉写入本地配置的凭据
		_ = runner.Run(ctx, repoDir, "remote", "set-url", "origin", gitrun.CleanURL(v.Source.URL))
	}

	if canceled() {
		return
	}

	// ── 3. 整理引用（丢弃平台专属的 PR 引用，避免推送被拒）──────────
	step("整理引用", 44)
	m.dropTransientRefs(ctx, runner, repoDir, j)

	out, err := runner.Output(ctx, repoDir, "for-each-ref", "--format=%(refname)")
	if err != nil {
		j.finish(StatusFailed, "读取引用失败："+gitrun.DescribeError(err, out))
		return
	}
	stats := countRefs(out)
	j.setStats(stats)
	j.Log("info", fmt.Sprintf("源仓库引用：分支 %d 个 / 标签 %d 个 / notes %d 个 / 其他 %d 个",
		stats.Branches, stats.Tags, stats.Notes, stats.Others))

	if stats.Branches == 0 && stats.Tags == 0 && stats.Notes == 0 && stats.Others == 0 {
		j.finish(StatusFailed, "源仓库没有任何分支或标签，已中止以免清空目标仓库")
		return
	}

	// ── 4. 同步 LFS 对象 ──────────────────────────────────────────
	lfsReady := false
	if opt.LFS {
		step("检查 git-lfs", 48)
		if err := runner.Run(ctx, repoDir, "lfs", "version"); err != nil {
			j.Log("warn", "当前环境未安装 git-lfs，已跳过 LFS 对象同步")
		} else {
			lfsReady = true
			step("拉取 LFS 对象", 52)
			if err := runner.Run(ctx, repoDir, "-c", "remote.origin.url="+srcURL, "lfs", "fetch", "--all"); err != nil {
				j.Log("warn", "LFS 拉取未完成（仓库可能未使用 LFS）："+gitrun.DescribeError(err, runner.Tail()))
			}
		}
	}

	if canceled() {
		return
	}

	// ── 5. 推送 ───────────────────────────────────────────────────
	step("推送到目标仓库", 60)
	var pushArgs []string
	if opt.Mirror {
		j.Log("info", "模式：完全镜像（目标仓库将与源仓库完全一致，多余的分支/标签会被删除）")
		pushArgs = []string{"push", "--mirror", "--progress", dstURL}
	} else {
		prefix := ""
		if opt.Force {
			prefix = "+"
		}
		refspecs := []string{prefix + "refs/heads/*:refs/heads/*"}
		if opt.Tags {
			refspecs = append(refspecs, prefix+"refs/tags/*:refs/tags/*")
		}
		if opt.Notes {
			refspecs = append(refspecs, prefix+"refs/notes/*:refs/notes/*")
		}
		j.Log("info", "模式：同步选定引用（不删除目标仓库中已有的分支）")
		pushArgs = append([]string{"push", "--progress", dstURL}, refspecs...)
	}

	if err := runner.Run(ctx, repoDir, pushArgs...); err != nil {
		if canceled() {
			return
		}
		msg := "推送失败：" + gitrun.DescribeError(err, runner.Tail())
		if h := pushHint(runner.Tail()); h != "" {
			msg += " —— " + h
		}
		j.finish(StatusFailed, msg)
		return
	}

	if canceled() {
		return
	}

	// ── 6. 推送 LFS 对象 ──────────────────────────────────────────
	if lfsReady {
		step("推送 LFS 对象", 96)
		if err := runner.Run(ctx, repoDir, "lfs", "push", "--all", dstURL); err != nil {
			j.Log("warn", "LFS 推送未完成："+gitrun.DescribeError(err, runner.Tail()))
		}
	}

	j.Log("success", fmt.Sprintf("同步完成：分支 %d 个 / 标签 %d 个", stats.Branches, stats.Tags))
	j.finish(StatusSuccess, "")
}

// dropTransientRefs 删除 refs/pull、refs/merge-requests 等平台专属引用。
// 这些引用从 GitHub 镜像克隆时会出现，直接推送到 GitLab/Gitea 通常会被拒绝。
func (m *Manager) dropTransientRefs(ctx context.Context, r *gitrun.Runner, dir string, j *Job) {
	var refs []string
	for _, prefix := range []string{"refs/pull", "refs/merge-requests"} {
		out, err := r.Output(ctx, dir, "for-each-ref", "--format=%(refname)", prefix)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				refs = append(refs, s)
			}
		}
	}
	if len(refs) == 0 {
		return
	}
	j.Log("info", fmt.Sprintf("发现 %d 个 PR 引用（refs/pull、refs/merge-requests），同步时将跳过", len(refs)))
	for _, ref := range refs {
		_, _ = r.Output(ctx, dir, "update-ref", "-d", ref)
	}
}

func parseProgress(text string) (phase string, pct int, ok bool) {
	mm := progressRe.FindStringSubmatch(text)
	if mm == nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(mm[2])
	if err != nil {
		return "", 0, false
	}
	return strings.ToLower(mm[1]), n, true
}

// mapProgress 把 git 的对象进度映射到任务总进度。
func mapProgress(phase string, pct int) (int, bool) {
	switch phase {
	case "counting", "compressing", "receiving", "resolving":
		return 12 + pct*32/100, true // 12% ~ 44%
	case "writing":
		return 60 + pct*34/100, true // 60% ~ 94%
	}
	return 0, false
}

func countRefs(out string) Stats {
	var s Stats
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "refs/heads/"):
			s.Branches++
		case strings.HasPrefix(line, "refs/tags/"):
			s.Tags++
		case strings.HasPrefix(line, "refs/notes/"):
			s.Notes++
		default:
			s.Others++
		}
	}
	return s
}

func cacheKey(raw string) string {
	sum := sha1.Sum([]byte(strings.ToLower(gitrun.CleanURL(raw))))
	return hex.EncodeToString(sum[:])[:16]
}

func describeCloneErr(err error, tail string) string {
	base := "克隆源仓库失败：" + gitrun.DescribeError(err, tail)
	low := strings.ToLower(tail)
	switch {
	case strings.Contains(low, "authentication failed"),
		strings.Contains(low, "could not read username"),
		strings.Contains(low, "invalid credentials"),
		strings.Contains(low, "returned error: 401"):
		base += " —— 请检查源仓库的账号/密码或访问令牌。"
	case strings.Contains(low, "not found"),
		strings.Contains(low, "repository not found"),
		strings.Contains(low, "returned error: 404"):
		base += " —— 源仓库地址可能不正确，或当前账号无权访问。"
	}
	return base
}

func pushHint(tail string) string {
	low := strings.ToLower(tail)
	switch {
	case strings.Contains(low, "authentication failed"),
		strings.Contains(low, "could not read username"),
		strings.Contains(low, "invalid credentials"),
		strings.Contains(low, "returned error: 401"),
		strings.Contains(low, "returned error: 403"):
		return "请检查目标仓库的账号/密码或访问令牌权限（需要 write_repository 权限）"
	case strings.Contains(low, "not found"),
		strings.Contains(low, "returned error: 404"),
		strings.Contains(low, "does not appear to be a git repository"):
		return "目标仓库可能不存在，请先在 GitLab / Gitea 中创建同名空仓库（不要勾选初始化 README）"
	case strings.Contains(low, "pre-receive hook declined"),
		strings.Contains(low, "protected branch"),
		strings.Contains(low, "you are not allowed to push"):
		return "目标仓库存在受保护分支/标签规则，请先解除保护或换用有权限的账号"
	case strings.Contains(low, "non-fast-forward"),
		strings.Contains(low, "fetch first"),
		strings.Contains(low, "rejected"):
		return "目标仓库已有不同的提交历史，建议勾选「完全镜像」或「强制推送」"
	case strings.Contains(low, "no space left"):
		return "磁盘空间不足"
	}
	return ""
}
