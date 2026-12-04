# Git 仓库同步

一个单二进制的 Web 工具：填入**源端**（Gitea / GitLab / GitHub / 任意 Git）和**目标端**各一份账号，再按行填要同步的仓库地址，即可把每个源仓库的**全部分支、标签、Notes、LFS 对象**完整镜像到对应目标仓库，并实时查看同步日志。

支持**一次添加多个「源 → 目标」仓库对**，按添加顺序排队执行（并发数由 `MAX_CONCURRENT` 控制）。

- 后端：Go（仅标准库，无第三方依赖）
- 前端：原生 HTML/CSS/JS，通过 `go:embed` 内嵌，**无需 Node/npm**
- 部署：编译产物是一个可执行文件 + 一个 `.env`，适合离线环境

---

## 界面预览

**同步配置**：顶部是源端 / 目标端各一份共用账号，下面每行填一对仓库地址。行尾 **＋** 追加一行、**✕** 删除该行，每行下方实时显示「测试连接」的结果（两端的分支数、标签数、默认分支）。

![同步配置界面：共用账号 + 多行仓库地址 + 逐行连接检测](imgs/image.png)

**同步执行**：左侧任务列表按提交顺序排队，逐条显示源 → 目标、完成时间与状态；右侧是选中任务的实时日志与进度条，推送时能看到 `[new branch]`、`[new tag]` 的逐条回显。

![同步任务列表与实时日志](imgs/image1.png)

---

## 一、快速开始（WSL / Linux）

```bash
cd /mnt/d/DDD/xxx/yt/sync_git_code

# 1. 环境要求：Go >= 1.21，git >= 2.20
go version
git --version

# 2. 编译（无第三方依赖，不需要联网下载模块）
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o syncgit .

# 3. 首次运行前生成配置
cp .env.example .env
# 修改登录密码，建议同时改端口
#   APP_PASSWORD=你的密码
#   APP_PORT=8090

# 4. 启动
./syncgit
```

浏览器打开 `http://localhost:8090`，输入 `APP_PASSWORD` 登录。

### 交叉编译到 Linux 服务器

```bash
chmod +x build.sh
./build.sh linux          # 产出 syncgit-linux-amd64 / syncgit-linux-arm64
./build.sh all            # 额外产出 windows / darwin 版本
```

拷贝到服务器：

```bash
scp syncgit-linux-amd64 .env.example user@server:/opt/syncgit/
# 服务器上
cd /opt/syncgit && mv syncgit-linux-amd64 syncgit && chmod +x syncgit
cp .env.example .env && vi .env
./syncgit
```

> 可选的 `upx`：构建脚本检测到 `upx` 会自动压缩二进制（约 8MB → 3MB）。
> 需要 LFS 同步时，在运行机器上安装 `git-lfs`：`sudo apt install git-lfs && git lfs install`。

---

## 二、使用步骤

1. **账号（只填一次）**：源端选平台类型 + 用户名 + 密码/访问令牌；目标端同理。这两份账号对下面**所有行**生效，公网仓库可以留空。
2. **仓库地址行**：每行填一对地址（`https://gitea.example.com/owner/repo.git` → `https://gitlab.example.com/group/repo.git`）。**目标仓库必须已在 GitLab / Gitea 中创建好（空的、不要初始化 README）**，本工具不会替你创建项目。
3. 点 **测试连接**：逐行 `ls-remote`，在该行下方显示两端的可访问分支数、标签数和默认分支，失败直接标红。
4. 按需勾选选项，点 **开始同步**（多行时是 **同步全部 (N)**），右侧实时输出日志。

### 一次同步多个仓库

点行尾的圆形 **＋** 就多一行地址，只填地址即可 —— 账号共用顶部那一份。

- 行尾的 **✕** 删掉该行（只剩一行时不显示）。
- 地址框里按 **回车** 也会追加一行；账号区密码框里回车则直接开始同步。
- 填了地址的行才算数：按钮会变成 **同步全部 (N)**，点一次全部提交，按**行序**排队执行。
- **测试连接** 会把所有填了地址的行依次测一遍，异常那一行在行下方标红。
- 配置（平台类型、用户名、所有地址行、选项，**不含密码**）存在浏览器 localStorage，刷新不丢；密码只留在内存里。

提交后，任务列表会显示每条任务的执行状态与**排队位次**，点任意一条可看它自己的实时日志。

### 选项说明

| 选项 | 默认 | 含义 |
| --- | --- | --- |
| 完全镜像 | ✅ | 使用 `git push --mirror`：目标仓库与源**完全一致**，目标上多出来的分支/标签会被删除 |
| 强制推送 | ✅ | `+refs/...` 强制覆盖目标已有历史；关闭后遇到分叉会失败 |
| 同步标签 | ✅ | 同步 `refs/tags/*` |
| 同步 Notes | ✅ | 同步 `refs/notes/*` |
| 同步 LFS | ⬜ | `git lfs fetch --all` + `git lfs push --all`，需要两端都支持 LFS |
| 复用缓存 | ✅ | 首次全量 `clone --mirror` 到 `data/cache/`，之后只做增量 `fetch --prune`，大仓库第二次同步会快很多 |

### 凭据怎么填

| 平台 | 建议 |
| --- | --- |
| GitLab | 用户名填你的账号，密码填 **Personal Access Token**（scope 勾 `read_repository` + `write_repository`） |
| Gitea | 用户名 + 密码即可；或「设置 → 应用 → 生成令牌」，密码填令牌 |
| GitHub | 密码位置填 **Personal Access Token**（`repo` scope） |
| SSH 地址 | 地址可直接填 `git@host:owner/repo.git`，此时用户名/密码留空，依赖运行用户的 ssh key / ssh-agent |

---

## 三、同步范围与边界

**会同步**（git 层面完整镜像）：

- 所有分支 `refs/heads/*`（含已删除分支的同步删除）
- 所有标签 `refs/tags/*`
- `refs/notes/*`
- 完整提交历史、所有对象
- LFS 对象（可选）

**不会同步**（属于平台侧数据，git 协议无法携带）：

- Issues、Pull/Merge Requests、Wiki、Releases（附件）
- 分支保护规则、成员权限、Webhook、CI 变量
- 仓库描述、头像、Star/Fork 关系
- 服务端 Git Hooks

这类数据需要用平台的 API 迁移（如 GitLab 的项目导入、Gitea 的迁移功能）。本工具专注代码与引用层面的完整镜像。

> 另外：从 GitHub 镜像来的 `refs/pull/*`、`refs/merge-requests/*` 这类 PR 引用会在推送前自动剔除，否则 GitLab 会拒绝。

---

## 四、配置项（.env）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `APP_PASSWORD` | `admin` | 网页登录密码，**务必修改** |
| `APP_PORT` | `8090` | 监听端口 |
| `DATA_DIR` | `./data` | 数据目录（缓存仓库、任务历史），相对路径基于可执行文件位置 |
| `GIT_BIN` | `git` | git 可执行文件路径 |
| `MAX_CONCURRENT` | `2` | 同时执行的同步任务数（批量提交时其余任务排队） |

环境变量优先级高于 `.env`。

---

## 五、接口（供脚本调用）

除登录外均需会话 Cookie：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/login` | `{"password":"..."}` |
| GET | `/api/session` | 查询登录状态 |
| GET | `/api/jobs` | 任务列表 |
| POST | `/api/jobs` | 创建单个同步任务 |
| POST | `/api/jobs/batch` | 批量创建（单次最多 100 条），`{"items":[CreateRequest...]}`，返回 `{jobs:[...], errors:[{index,error}]}` |
| GET | `/api/jobs/{id}` | 任务详情 |
| GET | `/api/jobs/{id}/logs?since=N` | SSE 日志流 |
| POST | `/api/jobs/{id}/cancel` | 取消任务 |
| POST | `/api/precheck` | 连通性预检 |

创建任务示例：

```bash
curl -c cookie.txt -X POST http://127.0.0.1:8090/api/login \
  -H 'Content-Type: application/json' -d '{"password":"admin"}'

curl -b cookie.txt -X POST http://127.0.0.1:8090/api/jobs \
  -H 'Content-Type: application/json' -d '{
    "source": {"type":"gitea","url":"https://gitea.example.com/dev/app.git","username":"dev"},
    "sourcePassword": "源仓库token",
    "target": {"type":"gitlab","url":"https://gitlab.example.com/group/app.git","username":"bot"},
    "targetPassword": "目标仓库token",
    "options": {"mirror":true,"force":true,"tags":true,"notes":true,"lfs":false,"useCache":true}
  }'
```

---

## 六、常见问题

**推送失败：`pre-receive hook declined` / `protected branch`**
目标仓库的默认分支（如 `main`）受保护，非授权账号无法强推。在目标项目「设置 → 仓库 → 保护分支」中临时放开，或用 Maintainer/Owner 账号。

**推送失败：`not found` / 404**
目标项目不存在。请先在 GitLab/Gitea 创建**空项目**（不要勾选初始化 README），本工具不会自动建项目。

**推送失败：`non-fast-forward` / `rejected`**
目标仓库已有不同的历史。勾选「完全镜像」+「强制推送」。

**克隆失败：`Authentication failed`**
GitLab/Gitea 用密码登录常被 MFA 拦截，请改用 Personal Access Token；并确认账号对仓库有读权限。

**大仓库同步很慢 / 占空间**
首次是全量对象传输，无法避免。保留 `data/cache/` 目录，第二次起只传增量。磁盘占用约等于仓库 `.git` 大小。

**中途取消了怎么办**
已拉取的对象保留在 `data/cache/` 里，重新点「开始同步」会从断点继续（增量 fetch）。

**`git-lfs` 未安装**
勾选 LFS 但机器上没有 git-lfs 时，任务会打一条警告并跳过 LFS，代码同步不受影响。

**多任务并发**
批量提交后按**提交顺序**排队（FIFO），同时最多跑 `MAX_CONCURRENT` 个。对于**同一个源仓库**的多个任务会自动串行（共用同一份镜像缓存），避免互相破坏。

**批量提交时个别仓库失败**
创建阶段失败（地址不合法、源与目标相同）的任务不会被创建，页面上那一行下方会用红字说明原因，其余行正常提交。改完地址再点一次即可。运行阶段失败的任务会在任务列表标红，点开看日志末尾的错误说明。

---

## 七、目录结构

```
.
├── main.go                     # 入口：配置、路由、优雅退出
├── internal/
│   ├── config/                 # .env / 环境变量
│   ├── auth/                   # 内存会话 + 常量时间密码校验
│   ├── gitrun/                 # git 命令封装：流式输出、脱敏、进程组取消
│   ├── syncjob/                # 任务模型、日志流、调度、同步流程
│   └── httpapi/                # HTTP 接口 + SSE
├── web/                        # 前端（内嵌进二进制）
│   ├── index.html
│   ├── style.css
│   └── app.js
├── imgs/                       # 文档截图（不参与编译）
├── build.sh
└── .env.example
```

运行时数据：

```
data/
├── cache/<hash>.git            # 源仓库镜像缓存（增量同步用）
├── work/<jobId>.git            # 关闭「复用缓存」时的临时仓库，任务结束即删
└── jobs.json                   # 任务历史（含最近 200 行日志）
```
