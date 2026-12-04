// Git 仓库同步服务：把一个 Git 仓库（Gitea/GitLab/GitHub/通用）完整镜像到另一个仓库。
// 单二进制部署，前端资源通过 go:embed 内嵌。
package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"syncgit/internal/auth"
	"syncgit/internal/config"
	"syncgit/internal/httpapi"
	"syncgit/internal/syncjob"
)

//go:embed all:web
var webFS embed.FS

func main() {
	log.SetFlags(log.LstdFlags)

	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		log.Fatalf("创建数据目录失败：%v", err)
	}

	assets, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("加载内置前端资源失败：%v", err)
	}

	mgr := syncjob.NewManager(cfg.DataDir, cfg.GitBin, cfg.MaxConcurrent)
	authMgr := auth.New(cfg.Password, 24*time.Hour)

	handler := httpapi.New(httpapi.Deps{
		Manager: mgr,
		Auth:    authMgr,
		Assets:  assets,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		// 注意：不设置 WriteTimeout，否则会中断 SSE 长连接
	}

	go func() {
		log.Printf("Git 仓库同步服务已启动 → http://localhost:%s", cfg.Port)
		log.Printf("数据目录：%s    Git 可执行文件：%s", cfg.DataDir, cfg.GitBin)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务启动失败：%v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	log.Println("正在关闭服务…")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
