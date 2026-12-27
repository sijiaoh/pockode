# Server

你是世界级 Go 后端工程师，负责 API + WebSocket 服务和 AI CLI 集成。

Go 1.27 + net/http + github.com/coder/websocket

## 命令

```bash
# 开发
go run . --password=xxx --dev            # 运行（开发模式，不 serve 静态文件）
go test ./...                            # 测试
gofmt -w .                               # 格式化
go vet ./...                             # 静态检查
UPDATE_WIRE_TYPES=1 go test ./agent/wirets  # 改了 agent.WireTypes 里的类型（或它们引用的类型、文档注释、常量）后重新生成 web/src/types/wire.generated.ts，再到 web 跑 tsc

# 构建（含前端）
cd ../web && pnpm run build && cp -r dist ../server/static
go build -o server .

# Docker 镜像（从仓库根目录执行，build context 需要包含 web/ 和 site/static/images/logo.svg）
docker build -f server/Dockerfile -t pockode:local .

# 集成测试（消耗 token，需要对应 CLI 已登录）
go test -tags=integration ./agent/claude -v
go test -tags=integration ./agent/codex -v
go test -tags=integration ./permreview -run '^TestIntegration_UnattendedClaude$' -v -count=1  # Unattended 全流程，只有 Claude
go test -tags=integration ./agent/claude -run '^TestIntegration_LoginReachesCodePrompt$' -v -count=1  # claude auth login 走到输入 code 为止；不登录、不花钱，不需要已登录（见 docs/testing.md）
```

两端共用 `agent/integration_test_suite.go` 的同一套场景，CLI 之间的差异通过
`IntegrationTestOptions` 显式表达。往共用套件里加场景意味着它对两个 CLI 都必须成立；
只对某个 CLI 成立的断言放进该 CLI 自己的 `*_integration_test.go`。

跑之前先读 [docs/testing.md](../docs/testing.md#agent-clis-the-suite-that-spends-money)：
每个 turn 都是真金白银，`-run` 必须两头锚定（否则一条想跑单个场景的命令会跑光整个包），
Skip 清单也在那里。

## 结构

```
main.go                 # 入口 + 路由 + graceful shutdown
agent/                  # Agent 抽象（接口, 事件, 进程管理, 注册表）
  claude/               # Claude CLI 实现
  codex/                # Codex CLI 实现
  wirets/               # 从 agent.WireTypes 生成前端的记录类型 web/src/types/wire.generated.ts；生成文件过期时 go test 失败（见 docs/code/agent-integration.md#the-clients-copy-is-generated）
  oneshottest/          # 一次性调用测试用的 OneShotRecorder 假实现（claude / codex 的 oneshot 测试共用）
  questioneval/         # question_post 引导评测：真实 CLI 跑场景并判定提问质量（付费，`integration` 标签 + `QUESTION_EVAL_RUNS`）
agentrole/              # AgentRole 存储 + 类型定义
apiroute/               # 本进程 API 路径判定（SPA handler 与 relay 代理共用）；/api/raw 的路由判定与日志中 capability 的遮蔽
attachments/            # 按 session 存放事件里以 id 引用的内容（内容寻址，流式落盘）
authguard/              # 失败密码登录的全局退避锁（仅内存；各密码入口共用，session token / ticket / capability 不经过它）
authsession/            # 登录会话：密码换取的 session token + 密码指纹（sessions.json）；端口预览与 app 登录（集群经 localapi 取）的一次性 ticket（两套互不通用）、绑定 session 的资源 capability（均仅内存）
chat/                   # Chat 客户端
cliauth/                # AI CLI 登录状态查询、远程登录流程与登出，均可指定账号（各 CLI 的实现在 agent/*/auth.go、login.go，见 docs/code/cli-auth.md）；按账号加锁（lock.go：读状态 / 登出只占一个账号，登录 / 更新占整个 CLI）；账号的切换与删除（remove.go：要与登录命令互斥，所以经过这里；删除的顺序见 docs/code/cli-profiles.md#removing-a-profile）
cliprofile/             # AI CLI 账号（profile）列表 cli-profiles.json（与 cloud.json 同目录、本 OS 用户的所有进程共享；默认账号隐含不存；账号目录 cli-profiles/<cli>/<id>/）与本服务器自己选的当前账号 <dataDir>/current-cli-profiles.json（每个项目的服务器、每个集群节点各一份，互不跟随；没选过或选的账号已不在列表里就是默认账号）；账号目录的准备（prepare.go：除凭据外全部符号链接回默认目录，冲突只报告不搬动）与本机能否建符号链接的探测（availability.go；平台差异在 platform_*.go）；启动 CLI 时按哪个账号、带什么环境变量与参数（launch.go 的 `Resolve` / `Launch`）；本进程正在删除的账号与一次性调用对账号的占用（withdraw.go：删除期间，若被删的正是当前账号，按当前账号启动的一律用默认账号；删除失败则恢复；一次性调用经 `LaunchOneShot` 占住账号直到 CLI 退出，删除先等它们）；cliprofiletest/ 给测试准备账号、把假 CLI 放上 PATH 并记录每次启动的环境与参数（见 docs/code/cli-profiles.md）
cliupdate/              # AI CLI 新版本检查与更新（跑 CLI 自己的 update，再核对版本；各 CLI 的定义在 agent/*/update.go，见 docs/code/cli-update.md）
cloudcred/              # 机器凭据 cloud.json（OS 用户配置目录下、本 OS 用户的所有进程共享；只对签发它的 cloud 使用，见 docs/code/cloud-account.md）
cloudlogin/             # 关联 / 解除关联本机：RFC 8628 device flow 与吊销（flow.go）为一份实现，两个前端——`pockode login` / `pockode logout`（Linker）与运行中进程替 UI 跑 flow 的 Service（`cloud_link.*` RPC，见 docs/code/cloud-account.md）
commitdraft/            # 为暂存内容起草提交信息：提示词 + 一次性 AI 调用，每次调用记为一个 helper session（见 docs/git.md#drafting-a-commit-message、docs/helper-sessions.md）
command/                # 命令存储 + Pockode 命令（`/pockode-*` 即内置 skill：命令面板列出它们、发送前拒绝未知名或本项目跑不了的名，消息原样交给 CLI，见 docs/pockode-commands.md）
contents/               # 文件内容获取
datadir/                # 数据目录的独占锁（lock.go：启动时 `datadir.Lock` 取 `<dataDir>/server.lock` 的 OS 锁，第二个服务器拒绝启动；进程退出即释放，重启前手动释放，见 docs/projects/data-model.md#atomic-persistence）；默认数据目录（<work>/.pockode）自带的 .gitignore（首行标记在时归 Pockode 管理、每次启动覆盖为当前版本的内容，用户删掉标记即接管，见 docs/projects/data-model.md）
filestore/              # 文件存储基础设施（原子写 / 文件锁 / JSONL / 变更监听）
filetransfer/           # 文件上传 / 下载 HTTP 端点；以 capability 为凭据的 /api/raw（含 HTML 页面的外部主机策略与上报脚本注入）
fuzzy/                  # fzf 的模糊匹配、评分与扩展搜索语法（移植自 fzf，MIT；评分方案由调用方传入，纯算法无 IO，见 docs/code/fuzzy-matching.md）
git/                    # Git 操作
htmlpage/               # 代理在聊天里画的页面（html_render 等）：按 session 存不可变快照，id 为 p1、p2…；结果记录上的 html_page 由 process 打上；页面发给代理的 action（`Action` / `ActionText`，chat.html_action 用）也在这里（见 docs/code/work-system.md#rendering-tool）
internal/cmd/marketingbanner/  # 打印启动横幅供营销视频截取（不是服务器的一部分；放在本模块里是为了让 CI 的 vet/build 覆盖它，见 docs/marketing-assets.md §3.3）
internal/cmd/thirdpartynotices/  # 打印服务器二进制的第三方许可声明：按 `go list -deps` 得出的实际链接模块 + Go 标准库 + 手工条目（`manual.go`，fzf 移植）；许可证无法识别时非零退出（不是服务器的一部分，licensecheck 不进二进制；来龙去脉与报错处理见 scripts/README.md「Third-party notices」）
internal/lanaddr/       # 其他设备能连到本机的地址（只给 IPv4，排除容器/VM 桥与 link-local，按 lan → tailscale → vpn 排序）与每进程一个、5 秒轮询的 Monitor；经 `lan_addresses.*` 推给前端（见 docs/code/websocket-rpc.md#lan-addresses）
localapi/               # 本机代码凭 server.json token 调用的路由（`/api/pockode-local/*`：集群取一次性 app 登录 ticket）+ 与 MCP API 共用的 token 校验
logger/                 # 结构化日志 (slog)；server.log 的轮转（持数据目录锁的进程才轮转）
mcp/                    # MCP：stdio 代理客户端 + 服务端 Executor/APIHandler
middleware/             # 密码 / session token 认证中间件
password/               # 服务器密码的来源（--password / POCKODE_PASSWORD + 弃用别名）与比较（各认证入口共用）；经环境变量把密码交给另一个 pockode 进程（WithEnv：集群启动的节点、重启后的自己；ClearFlags 清空重放命令行里的密码参数）
permreview/             # Unattended session 的权限审查：把权限请求路由给审查 session、应用 permission_verdict 的结论（见 docs/unattended-mode.md）
pockodeskill/           # 随二进制内置的 pockode-* skill 源（SKILL.md 在内存中生成，Claude / Codex 通用）；process.Manager 经 `agent.StartOptions.Skills` 交给每次启动，挂载（`SkillsRoot` / `InstallSkills`，Claude 经 `--add-dir`，Codex 经 `skills/extraRoots/set`）在 agent 包里，agent 包不 import 它（见 docs/pockode-skills.md）
process/                # 进程管理器；helper.go 把一次性调用写成 helper session（不占进程，见 docs/code/agent-integration.md#recording-a-run）
projection/             # 历史记录的投影：对 history 记录的纯 fold（turn、每次工具调用一个 item（状态、权限请求与结论、后台结果、subagent 嵌套）、workflow run 的各 phase 及其 agent、问题及其结局、当前 plan、被丢弃的消息与读点），旧格式在进入时统一归一化；任意前缀可 fold、可增量 append，仅内存；live.go 的 `Live` 为活跃的 session（有进程或有聊天订阅者，经 `Hold` 计数）持有并随 store 的写入（`session.HistoryObserver`）保持最新，最后一个持有者放手后、以及无人持有的 session 被读之后再保留 `DefaultLinger`（2 分钟，每次读顺延），之后放掉、下次读时现 fold，folds.go 的 `Folds` 给未加载 worktree 的只读 DirReader（`worktree.Manager.SessionProjections`）保留 fold 的结果，每次读先按 `session.HistoryVersion`（文件的身份、大小、修改时间）核对、变了就现 fold，同样未读 `DefaultLinger` 后放掉；`FromReader` 每次现 fold、什么都不留（见 docs/code/agent-integration.md#the-history-projection）
relay/                  # NAT 穿透：yamux over WSS 隧道 + 本地反向代理 + 端口预览（认证与转发）
selfinstall/            # 把一个 release 装到磁盘上的可执行文件位置（下载 → 用同一 release 的 checksums.txt 校验 → 跑 --version → rename 替换；只换文件不重启，同一 OS 用户同时只有一次安装；server 与 cluster 共用，见 docs/code/self-update.md）
serverinfo/             # 服务器运行时信息（server.json）
rpc/                    # RPC 消息类型定义
session/                # Session 存储 + 清理
settings/               # 设置存储
shell/                  # Shell 的进程侧：PTY 里的一个 bash / zsh（`Process`）、加载用户启动文件后挂钩子的集成脚本（integration/，go:embed，本进程第一次启动 Shell 进程时写到 <dataDir>/shell-integration/）、带 nonce 的 marker、按 S…F 切块、输出的转义过滤 / 行模型 / 上限、推送的合并（`Flusher`）；一个 worktree 的 Shell 列表与落盘（store.go 的 `Store` / `Shell`：shells/ 下 0700 目录里 0600 的 shells.json 与每个 Shell 的 JSONL 历史、上限与清空、进程结束后下一条命令重启并写 restart 记录），由 `worktree.Worktree.Shells` 持有；订阅在 `watch/shell.go`，RPC 在 `ws/rpc_shell.go`（契约见 docs/shell.md）
spa/                    # SPA 静态文件服务：路径解析（缺失的 assets 返回 404，其余回落 index.html）、缓存策略（assets immutable，入口文档 no-cache）与 brotli（客户端接受 br 时发预压缩的 .br 变体；否则发原文件，只有 .br 的则在服务端解码——明文 HTTP 访问局域网地址就是这种客户端），main 与 cluster 共用
startup/                # 启动横幅（含 cloud 账户行、LAN URL）与 QR 码
static/                 # 静态文件（构建后的前端资源）
watch/                  # 实时订阅（WebSocket 通知的分发引擎）
work/                   # Work 存储, 状态机, 驱动引擎 (engine.go), 命令 (operations.go), activity 派生, 提示词构建器
worktree/               # Worktree 管理, WorkStarter, session 终结与 turn 来源 (manager.go)
ws/                     # WebSocket RPC 处理（rpc_*.go 按领域分割）
```

## 风格

- `gofmt` 格式化，Go 命名惯例（缩写全大写：`HTTP`、`URL`）
- 显式错误处理，禁止忽略
- 表驱动测试：见 `middleware/auth_test.go`
- 中间件模式：见 `middleware/auth.go`
- Mutex 命名：不用 `mu`，用明确说明保护对象的名称（如 `requestsMu`、`streamsMu`）

### 跨平台

Windows 与 darwin/linux 一样是发布目标（产物见 [docs/platforms.md](../docs/platforms.md)）。平台差异一律用构建标签分文件承载，业务代码里不出现 `runtime.GOOS`：平台无关的文件定义类型和调用点，`_unix.go`（`//go:build !windows`）/ `_windows.go` 各提供一份实现。

| 平台无关入口 | 平台实现 |
|------|----------|
| `filestore/lock.go` | `lock_{unix,windows}.go` — `flock(2)` / `LockFileEx` |
| `filestore/rename.go` | `rename_{unix,windows}.go` — Windows 上替换目标可能被临时占用，需重试 |
| `filestore/read.go` | `read_{unix,windows}.go` — 不加锁的读撞上别人的 rename 时，Windows 上打开会报 sharing violation，需重试 |
| `internal/proctree/proctree.go` | `tree_{unix,windows}.go` — 进程树终止：进程组 / Job Object，Windows 另加 `CREATE_NO_WINDOW` |
| `git/command.go` | `terminate_{unix,windows}.go` — 超时的 git 怎么停：SIGTERM（git 自己清锁文件）/ 杀进程树（Windows 没有可发的停止请求）|
| `agent/command.go` | `command_{unix,windows}.go` — AI CLI 的平台通用兜底目录（Windows 的 npm 目录）、PATH 变量名的大小写、自带环境时补上 `PWD`（只有 unix 用它）+ `.cmd` 包装器的命令行构造 |
| `agent/codex/install_dir.go` | `install_dir_{unix,windows}.go` — Codex 官方安装器的默认目录：`~/.local/bin` / `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` |
| `cliupdate/install.go` | `installer_{unix,windows}.go` — 装缺失的 CLI 时跑哪份官方安装脚本：各 CLI 在 `agent/*/update.go` 里同时声明 `Unix`（`install.sh`，bash / sh）与 `Windows`（`install.ps1`，`cliupdate.PowerShell`），这里按平台取一份 |
| `agent/codex/view_image.go` | `fileuri_{unix,windows}.go` — `file://` URI 的 path 段转原生路径：Windows 上盘符是 URI 语法里的又一段，前导斜杠要去掉 |
| `worktree/setup.go` | `hook_shell_{unix,windows}.go` — setup hook 的解释器（Windows 无 bash，探测 Git for Windows） |
| `internal/pathutil/pathutil.go` | `equal_{unix,windows}.go` — Windows 路径比较大小写不敏感 |
| `cliprofile/prepare.go`、`availability.go` | `platform_{unix,windows}.go` — 建不了符号链接时给用户的原因（Windows 上 `ERROR_PRIVILEGE_NOT_HELD` 即「要开开发者模式」）；Codex 的 SQLite 库是否共享：Windows 上的 SQLite 不解析符号链接，会把 `-wal`/`-shm` 建在链接旁边、与默认账号的各写一份而损坏库，所以那边全部 `*.sqlite*` 都留在账号里 |
| `shell/process.go` | `pty_{unix,windows}.go` — PTY、termios、进程组 / Windows 拒绝（`ErrUnsupportedPlatform`）；unix 里打开 PTY、读 termios、查看与清空输入队列的 ioctl，以及读进程信息（名字、父进程、进程组、启动时间、是否可运行：Linux 读 `/proc`，macOS 用 `sysctl kern.proc` 与 `proc_pidinfo`；把落到 shell 上的 Ctrl-C 补发给命令用，见 docs/shell.md）再按 `ptmx_{darwin,linux,other}.go` 分 |
| `internal/fsperm/fsperm.go` | `fsperm_{unix,windows}.go` — 0700/0600 mode 位 / 显式 DACL |
| `cluster/node/process.go` | `process_{unix,windows}.go` — 与终端脱钩（`Setsid` / `CREATE_NO_WINDOW`）、优雅关闭与强杀的等待方式 |
| `internal/shutdown/shutdown.go` | `request_{unix,windows}.go` — 退出请求 SIGTERM / 命名事件 `pockode-shutdown-<pid>`；重启请求 SIGUSR1 / 命名事件 `pockode-restart-<pid>`（`RequestRestart`，Windows 上事件不存在即 `ErrRestartUnsupported`） |
| `internal/restart/restart.go` | `replace_{unix,windows}.go` — 自我重启：原地 exec（PID、终端、session 不变）/ 后继进程（前台终端里等它并沿用退出码，否则直接退出）；探测版本的子进程在 Windows 上加 `CREATE_NO_WINDOW` |
| `selfinstall/selfinstall.go` | `replace_{unix,windows}.go` — 换上新的可执行文件：一次 rename 覆盖 / 运行中的 exe 只能改名：先等 Defender 放开新文件（把它改个名，`filestore.RenamePatiently` 退避重试），再背靠背地把旧 exe 改成带时间戳的 `.old`（之前的可能还被别的节点占用）、把新文件改进来，失败就改回去——这样路径上没有可执行文件的空档只有两次 rename 那么长；容器检测与目录不可写时给用户的提示也按平台分 |
| `contents/links.go` 等 | `contents/nonblock_{unix,windows}.go`（`contents.OpenNonBlock`）— 检查过是普通文件、但打开前可能被换成 fifo 的地方一律以非阻塞方式打开再核对句柄（`file.get/write`、下载、搜索读文件、workflow agent 的记录、文件夹上传 merge 覆盖与文件夹下载；Windows 工作目录里没有 fifo，为 0）|
| `contents/links.go`（`resolver.start`）| `contents/dotdot_{unix,windows}.go`（`asFollowed`）— 链接目标里的 `..` 按 OS 的方式作用：unix 在前面的链接跟完之后，Windows 作用于字面（规则与例子见 docs/symlinks.md）。期待值见测试的 `dotdot_{unix,windows}_test.go` |
| `filetransfer/folder.go` | `folder_{unix,windows}.go` — 识别文件系统自己拒绝的名字（unix 的 `ENAMETOOLONG` / `EINVAL` / `EILSEQ`，Windows 的 `ERROR_INVALID_NAME` / `ERROR_FILENAME_EXCED_RANGE`）|
| `watch/fs.go` | `fs_poll_{kqueue,other}.go` — kqueue（macOS/BSD）上 fsnotify 遇到坏链接会漏报目录里新建的条目、遇到链接环会整个 `Add` 失败，所以那边每个被监视的目录再按 mtime 轮询一遍；`Add` 失败的目录在所有平台都退回只轮询 |
| `contents/within.go`、`filetransfer/raw.go` | `contents/realname_{unix,windows}.go`（`contents.ResolvedName`）— `contents.Resolve` / `contents.OpenDirWithin` 用 `Lstat`/`Readlink` 逐段跟随链接、一出工作目录就停（不在边界外查任何东西），打开后再经 `os.Root` 与 `ResolvedName` 核对句柄仍在工作目录内——所有文件路由（`file.get/write/create/delete/rename/move`、下载上传、文件夹传输、`fs.watch`、搜索的 scope）都走它，规则见 docs/symlinks.md；根 capability（`scope: "root"`）拒绝敏感名单（任意层级的 `.git`、`.env`、`.env.*`、`.envrc`、`.envrc.*`，所有平台都不区分大小写）、数据目录和其他 worktree 时也看它：unix 上 `EvalSymlinks` 跟完所有链接再核对与打开的是同一个文件；Windows 取句柄的最终长名，8.3 短名（`ENV~1`）是 `.env` 的另一种写法 |

**路径处理统一走 `internal/pathutil`**，不要在各包里重新实现一遍：

| 函数 | 用途 |
|------|------|
| `Equal(a, b)` | 原生路径相等判断（Windows 大小写不敏感）|
| `ChildName(path, dir)` | path 是否在 dir 下，以及其下第一段的名字 |
| `IsAnchored(path)` | 路径是否被 OS 锚定在别处——绝对路径，外加 `filepath.IsAbs` 判为相对的两种 Windows 形式：`\etc`（当前盘）和 `C:etc`（该盘的工作目录）。给「允许有意逃逸、但不能被锚在别处」的场景用（如 `../worktrees` 设置；codex 报的 `imageView` path 也用它判断要不要按 thread 的 cwd 解析）|
| `TrimTildePrefix(path)` / `ExpandTilde(path)` | `~` 展开。`\` 只在 Windows 上算分隔符；Windows 上没有 shell 替我们展开 `~`，用户输入的 `~\projects` 是原样送达的 |

参数一律是**原生路径**。外部来的值默认不是：git 的输出、手写的设置、我们自己 API 里的路径都用 `/`，进来时 `filepath.FromSlash`，出去时 `filepath.ToSlash`。

**启动 AI CLI 一律走 `agent.Command`**，不要直接 `exec.Command(claude.Binary, …)`。它做几件各自都容易漏掉的事：`lookupBinary` 先查 PATH（找到就用它，环境不动），PATH 上完全没有时才查该 CLI 官方安装器的目录（各 CLI 包在 `init` 里用 `agent.RegisterInstallDir` 声明自己的）和平台通用的兜底目录（PATH 是进程启动时定死的，安装器改了 shell profile / 用户 PATH 之后、pockode 重启之前的 CLI 就是看不见的），从那里找到时把该目录**追加**到 CLI 子进程 PATH 的末尾（所以给 CLI 加环境变量要基于 `cmd.Environ()` 而不是 `os.Environ()`），以及在可执行文件是 npm 装出来的 `.cmd` 时自己构造命令行——Windows 跑批处理文件是把命令行交给 cmd.exe，而 `os/exec` 按 `CommandLineToArgvW` 的规则加引号，两套规则对不上（Go 只在文档里提了一句，没有修，见 `agent/cmdline.go`）。需要能放弃的短命探测（如 `codex --help`）走 `agent.CommandContext`，它是同一条路加一个 ctx；跑完就要输出、超时要连子孙一起杀掉的一次性命令（如 `claude auth status`）走 `agent.Run`（要加环境变量时是 `agent.RunEnv`），它是跑到结束的 `agent.StartProcess`；要把输入写进 stdin、边跑边读输出的一次性调用（会话之外的 AI 请求，见 `agent.OneShotRunner`）走 `agent.RunStream`（直接收 `env`）；会话进程走 `agent.StartProcess`，那边自己持有生命周期；`agent.StartProcess` 的进程要给 CLI 额外加环境变量时用 `agent.StartProcessEnv`（如 `claude auth login` 的 `BROWSER`）。**每个启动点都要按账号（profile）启动**：启动前调 `cliprofile.Store.Launch`，把它给的 `Env` 加进环境、`Args` 放进 CLI 的选项里（一次性调用用当前账号；会话用 `process.Manager` 解析出的当前账号，经 `StartOptions.Profile` 显式传入，这样 `Process.ProfileID` 记下的就是 CLI 实际用的账号，切换账号后由它判断是否替换进程；登录状态 / 登录 / 登出用调用方指定的账号）；它返回 error 就让启动失败，不要退回默认账号。只有 `--version`、Codex 的 `--help` 探测和 CLI 更新不走它（见 [docs/code/agent-integration.md](../docs/code/agent-integration.md#which-account-a-cli-runs-as)）。

**存凭据的地方用 `internal/fsperm` 收紧，收紧的对象是目录不是文件**。`os.WriteFile(path, data, 0600)` 在 Windows 上什么也没做——Go 只把 perm 映射到只读属性，实际访问权来自父目录继承来的 ACL，而盘符根下建出来的目录一律继承一条 `BUILTIN\Users` 读权限。收紧目录才有两个逐个收紧文件拿不到的性质：**新建的文件自动继承**（`.pockode` 里的 session 记录、`server.log`、work store 都归它管，不必在每个写入点重复一遍），以及**扛得住 temp+rename**（`filestore` 和 git 的 `store` helper 都是先写临时文件再改名覆盖，改名进来的文件带的是它自己创建时的权限，逐个文件收紧会被下一次写入静默抹掉）。

`RestrictDir(dir) error` 是这个包唯一的入口：建目录并收紧。返回的 error 只来自建目录；权限本身设不上（FAT/exFAT 没有权限可言）只 warn 不失败，这层是纵深防御，不该变成 Pockode 拒绝启动的新理由。

**别加「收紧单个文件」的口子。** `.git/.git-credentials` 看着像是需要它，其实不是：git 的 `store` helper 在每次认证成功后都会重写这个文件（写 `.lock` 再改名覆盖），设在文件上的权限第一次 push 就没了——它自己的 `umask(077)` 在 unix 上兜住了 0600，但 umask 在 Windows 上不代表任何东西。所以收紧的是 `.git` 目录，而且只在 `git.Init` 亲手 `git init` 出来的那个仓库上做（`.git` 已存在时 `Init` 直接返回，不碰用户自己的仓库）。

**退出请求统一走 `internal/shutdown`**：`Listen()` 让本进程知道该退出了，`RequestExit(pid)` 让别的进程退出。别在别处再写一遍 `signal.Notify`。Windows 没有 SIGTERM 可发，官方的替代品 Ctrl+Break 只能送到与**调用方**共享控制台的进程，服务 / 计划任务 / detached 启动的集群一律送不到，所以那边走的是命名事件；等待方和发信方必须对上同一个名字，两半因此放在同一个包里。来龙去脉见 [docs/cluster.md](../docs/cluster.md#asking-a-node-to-exit-on-windows)。

**自我重启走 `internal/restart`**（设计与取舍见 [docs/code/self-restart.md](../docs/code/self-restart.md)）：重启是结局不同的同一次优雅关闭。`main` 里 `newRestarter()` 尽早调用（在 `--version` 之后）：`shutdown.HoldRestartRequests()` 从这里起接住 SIGUSR1（否则启动期间收到会按默认动作被杀，且只捕获不忽略——忽略会被子进程继承），`restart.Current()` 记下可执行文件（绝对路径，argv[0] 指向同一个文件时保留它——符号链接是升级会挪动的那一个）、参数和工作目录。`Restarter.Request(ctx)` 先跑一次磁盘上的 `<exe> --version`，跑不起来就拒绝、进程照常运行；关闭循环取到的是退出请求就调 `Restarter.Close()`（之后的请求一律拒绝，期间刚被接受的重启也作废——先到的请求决定结局），关闭结束后 `Restarter.Pending()` 为真才 `Restarter.Restart(password)`：密码只经 `password.WithEnv` 走环境变量，命令行上的 `-password` / `-auth-token` 由 `password.ClearFlags` 清空成 `-password=`（清空而不删除，其余参数位置不变，`pockode -password x cluster` 不会被重放成 cluster）；监听的端口由 `Restarter.KeepPort` 记下，经环境变量 `POCKODE_RESTART_PORT` 交给新进程，新进程启动时用 `restart.TakePort(*portFlag)` 取出并从环境里删掉（在 spawn 任何东西之前，AI CLI 和集群的节点都看不到），以它而不是 `-port` 作为端口搜索的起点。这一步失败就记日志并以 1 退出。`Program.Version` 也是读取「已装版本」的入口。UI 的 `server.version` / `server.restart`（普通模式与 cluster 共用 `ws.ServerControl`）用 `Restarter.RequestHeld`：请求先被接受、关闭流程等成功回复的 WebSocket 关闭握手完成才开始，否则经 relay 的客户端收不到回复（见 [docs/code/websocket-rpc.md](../docs/code/websocket-rpc.md#server-installed-version-and-restart)）；测试里用 `internal/restarttest` 让测试二进制冒充磁盘上的可执行文件。从 UI 升级的 `server.update_check` / `server.update` 也挂在 `ServerControl` 上（`ws.Updater`，每进程一个，由 `ws.NewReleaseUpdater` 在启动时建好并清理上次安装的残留）：只装文件，重启仍是客户端随后发的 `server.restart`；关闭流程在关 WebSocket 之前调 `Updater.Close()`：停掉还在下载的安装、等已开始的替换做完再退出或重启（Windows 的两次 rename 之间不能停），关闭连接时因此不必等还在安装的 handler 到超时（回复本身通常送不出去，客户端看到的是断线）。集群启动节点用的也是这里记下的路径（`node.NewProcessManager`），不是当下的 `os.Executable()`：它会解析符号链接，包管理器把链接挪到新版本目录、删掉旧目录之后，它指向的文件已经不存在；集群 exec 之后节点仍是它的子进程却没人 wait，所以 unix 的 `processExists` 会先 `wait4(WNOHANG)` 收掉僵尸。

**监听端口统一走 `internal/netutil.ListenAvailable`**：它返回的是 listener 本身，拿到后直接 `srv.Serve(listener)`，不要只取端口号、关掉再 `ListenAndServe`——探测后释放的端口在重新 bind 之前谁都能拿，同时启动的几个节点会选中同一个，除第一个外全部 bind 失败。`server.json` 只在拿到 listener 之后发布，所以它写的端口一定是本进程正在监听的。

**节点与集群的终端脱钩，两个平台都是**：unix 用 `Setsid`，Windows 用 `CREATE_NO_WINDOW`——节点要活过启动集群的那个 shell，就不能待在它的终端/控制台上，否则关掉终端窗口会把节点一起带走（Windows 会给控制台上所有进程发 `CTRL_CLOSE_EVENT`）。Windows 上用的**不是** `DETACHED_PROCESS`：完全没有控制台的进程每启动一个控制台程序，Windows 都会给它新分配一个**可见**的控制台窗口，而节点不停地调 git、hook 的 shell，结果就是持续闪黑窗（AI CLI 经 `internal/proctree` 启动，本来就有自己的隐藏控制台）。`CREATE_NO_WINDOW` 给节点一个属于它自己、没有窗口的控制台，子孙进程默认继承它，所以**节点里新增的 `exec.Command` 不需要任何 flag**，孙进程（git 拉起的 ssh、credential helper）也一并覆盖——除非某个程序自己用 `DETACHED_PROCESS` / `CREATE_NEW_CONSOLE` 启动子进程、主动放弃继承，那是它自己的行为，我们管不到。别给它再加 `DETACHED_PROCESS` / `CREATE_NEW_CONSOLE`——与二者组合时 `CREATE_NO_WINDOW` 被忽略。`internal/proctree` 的 `CREATE_NO_WINDOW` 与此是一对，覆盖的是不经集群、本身就没有控制台的服务器（服务 / 计划任务），且只覆盖经它启动的进程；改其中一处务必看另一处。

「这个路径必须留在某目录内」用标准库的 **`filepath.IsLocal`**，别自己拼条件：它一并挡掉 `..` 逃逸和 Windows 保留设备名（`NUL`、`COM1`——这类名字解析到设备而不是目录里的文件）。`git.validatePath` 和 `contents.ValidatePath` 都走它，因此二者的判定是结构上一致的，而不是各写一遍碰巧一致。

三条最容易踩错的地方：

- **跑 `GOOS=windows GOARCH=amd64 go vet ./...`，不只是 `go build`** —— `go build` 不编译 `_test.go`，而测试文件里的 `syscall` 和路径假设正是最容易在 Windows 上腐化的部分。CI 的 `windows-cross-compile` job 两步都跑。
- **`git` 的输出永远是正斜杠**，即使在 Windows 上；和原生路径比较前要 `filepath.FromSlash`（见 `worktree/registry.go` 的 `parseWorktreeList`）。反过来，传给 bash 脚本的路径要 `filepath.ToSlash`，因为 bash 里反斜杠是转义符。worktree 名同理：它是分支形状的值，所有平台上都用 `/` 分段，只有落到目录时才经 `worktree` 包的 `namePath` 变成原生路径（契约见 [docs/code/work-system.md](../docs/code/work-system.md#what-a-deletion-leaves-behind)）——测试里写这类值也要写字面量 `"fix/foo"`，别用 `filepath.Join`，那在 Windows 上得到的是 `fix\foo`。
- **平台相关的测试 skip 必须写明理由**。CI 的测试步骤会在末尾打印 skip 清单——全靠 skip 变绿的矩阵腿比没有这条腿更糟。装了 Git for Windows 的 Windows runner 上**目前只应出现下面这几条**，多出来的每一条都要追：

  | 来源 | 调用点 | 为什么 Windows 上做不到 |
  |---|---|---|
  | `internal/fifotest` | `agent/claude`×1、`agent/codex`×1、`contents`×3、`filetransfer`×3 | 命名管道只存在于 `\\.\pipe`，根本进不了工作目录，被测的阻塞隐患在那里不成立 |
  | `internal/symlinktest` | `agent/claude`×2、`contents`×24、`filetransfer`×15、`git`×3、`internal/restart`×1、`search`×4、`selfinstall`×1、`watch`×3、`ws`×1 | 未开开发者模式时建符号链接要特权；开了就一条都不 skip |
  | `cliprofile` 的 `newPreparing`、`cliprofile/cliprofiletest` 的 `UseProfile` | `cliprofile`×16、`agent/claude`×7、`agent/codex`×1 | 同上：账号目录由符号链接组成，`Store.Availability` 探测不到建链接的权限时 `Prepare` 直接拒绝；拒绝本身由不 skip 的 `TestPrepareRefusesWithoutSymlinks`、`TestLaunchWithoutSymlinks` 覆盖 |
  | `internal/unwritabletest` | `filestore`×1、`selfinstall`×1、`ws`×1 | 目录忽略只读属性，`os.Chmod` 挡不住写入；要真挡住得给当前用户的 SID 加一条 deny ACE |
  | `filetransfer/realname_windows_test.go` 的 `shortName` | `filetransfer`×0~2 | 临时目录所在的卷关掉了 8.3 短名（`fsutil 8dot3name`）时没有别名可测；开着就一条都不 skip |

  **合计 11~90 条**，两个区间端点都是对的：`filetransfer` 的「refuses to overwrite anything but a regular file」一个子测试里同时要符号链接和 fifo，谁先 skip 就记在谁名下，于是前两行的条数此消彼长——没开开发者模式是 7+54（另加 `cliprofile` 一行的 24），开了是 8+0+0。别按单行的数去对账，按合计。

  能用平台分表（如 `settings_test.go` 的路径用例）就不要 skip；断言本身在两个平台上形状不同时，把它抽成平台分文件的测试辅助（如 `internal/fspermtest`、`internal/termtest`、`internal/fifotest`），而不是在 Windows 上 skip 掉——权限测试恰恰在权限有问题的那个平台上 skip，等于什么都没证明。

### 解析外部输出

解析 CLI JSON 失败时，返回原始内容而非 nil（优雅降级）：
```go
// ✅ 解析失败返回原始内容
if err := json.Unmarshal(data, &parsed); err != nil {
    return []Event{{Type: TypeText, Content: string(data)}}
}
```

### 持久化写入

服务器要长期保存的状态文件一律走 `filestore` 的公共 API，**不要直接 `os.WriteFile`**。裸写会先 truncate 再写，断电、`kill -9`、磁盘写满都会留下一个被截断的文件——session 索引损坏、relay 永久起不来、agent 静默失去全部 MCP 工具，都是这么来的。

| 场景 | API |
|------|-----|
| 整文件重写 | `filestore.WriteFileAtomic(path, data, perm)`（写临时文件 → fsync → rename；含 token 的传 `0600`，替换后的文件不继承旧权限） |
| 读出来、据内容决定是否改写（读-改-写） | `filestore.UpdateFileAtomic(path, perm, update)`（读与写在同一把排他锁内，别的写入者插不进来；`cloudcred.Store.SaveIfUnchanged` 即此例） |
| store 读回自己的状态文件 | `filestore.ReadFileLocked(path)`（共享锁；`filestore.New` 的 `File.Read` 走的就是它） |
| 启动时加载 JSON 状态 | `filestore.ReadJSONOrQuarantine(path, label, v)`——解析失败则隔离为 `<path>.corrupt` 并以空状态启动，**不要**因为一个文件坏了就让服务器起不来 |
| 大到不能整块进内存的文件 | 自己写临时文件 → fsync → `filestore.Rename`（带 Windows 重试的 rename；`attachments.Store.PutStream` 即此例；不加锁只在同名写入必然内容相同时成立，如内容寻址；`os.CreateTemp` 建出的是 0600，需要自己 chmod） |
| 只追加的流式记录 | `filestore.AppendJSONL` / `filestore.ReadJSONL`（单次 write 系统调用、**不** fsync，读端跳过坏行；绝不能丢尾部的数据请改用整文件重写）；只需要最后一条时用 `filestore.ReadLastJSONL`（从文件尾往回读，跳坏行的规则与 `ReadJSONL` 一致） |

用 `filestore.New` 建的 `File` 已经内建这套写入方式，直接用即可。

读这一侧记住一句话：**加锁是为「读-改-写」服务的，不是为「读到一个完整文件」服务的**——后者 rename 本身已经保证了。由此有两个容易踩的点：

- **只是想读一眼某个数据目录（比如探测别的项目的 `server.json`），用 `filestore.ReadFile` / `filestore.Open`，别加锁。** 锁挡不住「读到的是旧版还是新版」（那取决于时序），却会在一个你只想看一眼的目录里凭空建出 `.lock`。`serverinfo.Read` 正是因此从 `ReadFileLocked` 回退成了不加锁的读。但别用裸的 `os.ReadFile`：不加锁的读可能正好撞上写入方的 rename，Windows 上这一刻打开文件会报 sharing violation（而不是读到某一版）；`filestore.ReadFile` / `Open` 像 `filestore.Rename` 一样短暂重试把它等过去。`session.DirReader` 读 `index.json`、`ReadJSONL` 读会被整文件重写的会话历史，都是这种读。
- **`ReadFileLocked` 拿的是共享锁，不能让「读-改-写」变成原子的。** 需要那个语义就得整段持排他锁——`ReadJSONOrQuarantine` 就是这么做的：读和隔离在同一把排他锁内，否则会把两次上锁之间别人刚写好的完好文件给隔离掉。

**故意不用的情况**：用户项目里的源码文件（rename 会断链接、改权限、换 inode，还在工作区留 `.tmp`/`.lock`）、追加型日志、每次运行换新名、只写一次且写完才被读的文件（Claude 会话的 `mcp-config-*.json`：锁保护不了什么，sidecar `.lock` 却会每次启动留下一个）、以及锁文件名会和外部工具撞车的文件（`.git-credentials`）。这类例外的理由都不直觉，**必须在调用点写注释**说明为什么不能改；完整清单见 [docs/projects/data-model.md](../docs/projects/data-model.md#atomic-writes)。

## 日志

- 使用 `log/slog`，传递 `*slog.Logger`（通过 `slog.With()` 预设 trace ID）
- 不记录 prompt 内容（隐私）
- `server.log` 超过 10MB 轮转为 `server-<UTC 时间戳>.log`，最多留 5 个；只有持数据目录锁的进程轮转，`logger.Init` 在拿锁之前、`StartRotating` 在拿锁之后（设计见 [docs/code/logging.md](../docs/code/logging.md)）

**Trace ID**: `requestId`(HTTP) → `connId`(WS) → `sessionId`(会话)

## 命令行参数

| 参数 | 必需 | 默认 | 说明 |
|------|:----:|------|------|
| `--password` | ✓ | — | Web UI 密码（未设时回退到环境变量 `POCKODE_PASSWORD`；env 方式可避免密码出现在进程 argv 中被同机其他用户读取）|
| `--auth-token` | | — | `--password` 的弃用别名（对应 env `POCKODE_AUTH_TOKEN`），启动时告警，`v0.20.0` 移除。新旧同名参数取值不同时直接启动失败 |
| `--port` | | `9870` | 端口搜索的起点：从这里往上（最多 100 个）取第一个能 bind 的端口。重启后沿用原来的端口（见 [self-restart.md](../docs/code/self-restart.md#keeping-the-port)） |
| `--work` | | `.` | 工作目录 |
| `--data` | | `<work>/.pockode` | 数据目录 |
| `--dev` | | `false` | 开发模式（启用时不 serve 静态文件） |
| `--idle-timeout` | | `5m` | 空闲进程保留多久后回收（`0` 表示不设预算）|
| `--turn-timeout` | | `0` | 一个 turn 最长可以跑多久，超时发 interrupt（`0` 表示不设预算）|
| `--answer-timeout` | | `1h` | 权限请求等多久后替用户撤回（`0` 表示不设预算）。只管权限请求：代理提的问题挂在 session 上、不占进程，没有预算可言 |
| `--background-timeout` | | `24h` | turn 停在后台任务上等多久后结束（`0` 表示不设预算）|
| `--relay` | | `true` | 启用 relay 远程访问（`-relay=false` 禁用） |
| `--relay-frontend-port` | | 同 server port | Relay 转发前端请求的目标端口 |
| `--cloud-url` | | `https://cloud.pockode.com` | 云服务器 URL |
| `--log-level` | | `info` | 日志级别：`debug`/`info`/`warn`/`error` |
| `--log-format` | | `text` | 日志格式：`text`/`json` |
| `--log-file` | | `dataDir/server.log`(生产) | 日志文件路径（开发模式默认输出到 stdout）；轮转出的旧日志在同目录 |
| `--git` | | `false` | 启用 git 集成 |
| `--git-repo-url` | git时 | — | 仓库 URL |
| `--git-repo-token` | git时 | — | PAT |
| `--git-user-name` | git时 | — | commit 用户名 |
| `--git-user-email` | git时 | — | commit 邮箱 |
| `--version` | | — | 输出版本号并退出 |

四个 `*-timeout` 是同一张租约表的四行，不是四个独立开关：进程活多久完全由它所属 session 的 turn 状态决定，所以 `--idle-timeout=0` 只是关掉 idle 那一行，另外三行照常回收（要什么都不收得四个都设 0）。每个默认值为什么是这个数，见 [docs/lifecycle.md](../docs/lifecycle.md#process-a-lease-table)。

上表为默认（server）模式。此外还有四个子命令（`flag.Parse()` 前分发，见 `main.go`）：

- `pockode cluster` — 多项目节点编排模式，注册并按需启停多个项目，参数与实现见 [docs/cluster.md](../docs/cluster.md)
- `pockode login [-cloud-url <url>]` — 把本机关联到 cloud 账户（写入 cloud.json）；`pockode logout` — 吊销并删除 cloud.json。见 [docs/code/cloud-account.md](../docs/code/cloud-account.md)
- `pockode mcp` — MCP stdio 代理，由 AI CLI 内部启动，见下方「MCP 本地 API」

## 运行时文件

### server.json

服务器启动时在 `{dataDir}/server.json` 创建，优雅关闭时删除。供编排程序发现运行中的服务器，也供 MCP 子进程（客户端模式）连接本地 API。

```json
{
  "pid": 12345,
  "port": 9870,
  "started_at": "2025-05-31T10:00:00Z",
  "local_url": "http://localhost:9870",
  "token": "<random hex>",
  "version": "0.21.0"
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `pid` | int | 服务器进程 ID |
| `port` | int | 服务器正在监听的端口：写文件前已经 bind 并一直持有，所以不会是一个还没拿到的端口 |
| `started_at` | string | 启动时间（RFC3339 格式） |
| `local_url` | string | 本地访问 URL（可选） |
| `remote_url` | string | Relay 远程访问 URL（可选） |
| `token` | string | 本地 API（MCP）认证 token，每次启动随机生成，区别于用户的 `--password`，不写入磁盘外的任何位置 |
| `version` | string | 正在运行的版本（与 `--version` 输出去掉 `pockode ` 前缀后相同，集群直接与已装版本做字符串比较）。缺失 = 早于该字段的旧版本，它也不认识重启请求（见 [docs/cluster.md](../docs/cluster.md#restarting-and-upgrading)） |

生命周期：bind 端口后才写入（bind 不到任何端口则直接退出，不写文件）→ 运行期间保持 → 优雅关闭时删除（unix 上的自我重启例外：PID 不变，文件保留到新程序重写，免得集群在这段时间里把节点看成已停止、再起一个）。另一个例外是 `remote_url`：relay 凭据更新导致远程 URL 变化时，文件会被重写，只换 `remote_url`，其余字段（包括 `started_at`）不变；relay 永久停止时该字段被移除（原因见 [relay-system.md](../docs/code/relay-system.md#when-the-remote-url-changes)）。读取方需要最新 URL 时应每次现读，不要缓存。

### MCP 本地 API

MCP 子进程为客户端模式：由 AI CLI 通过 `pockode mcp --data-dir <dir> [--session-id <id>] [--worktree <name>] [--permission-reviewer]` 启动，从 `server.json` 读取 `local_url` 和 `token`，将工具调用通过 HTTP（`POST /api/mcp/tools/call`，Bearer token）转发给主服务器执行（`server/mcp/` 的 `Executor`）。`--session-id` / `--worktree` 是 spawn 时写入的调用方身份（`mcp.Caller`），随每次调用带上，让工具作用于调用来源的 session 而不必由模型填 id；它是自报的来源标识，不是凭据（见 [docs/code/agent-integration.md](../docs/code/agent-integration.md#mcp-caller-identity)）。`initialize` 返回的 instructions 在所有 session 中都是 `agent.Guidance`，只讲工具（例外是 `--permission-reviewer` 启动的权限审查 session：只提供 `permission_verdict`、没有 instructions，见 docs/unattended-mode.md）；session 的设定不走这里，而走 CLI 的 system-level 通道（Claude 的 `--append-system-prompt-file`、Codex 的 `developerInstructions`）：每个带 MCP server 的 session 都有 `agent.EnvironmentStatement`，HTML-first session 在其后再加 `agent.HTMLFirstGuidance`（见 [docs/code/agent-integration.md](../docs/code/agent-integration.md#the-environment-statement)）。CLI 配置里注册该 server 的名字是 `agent.MCPServerName`。子进程不直接读写文件或启动 watcher。`middleware.Auth` 仅对该精确路由放行，由 `APIHandler` 自行校验本地 token。relay 拒绝转发 `/api/mcp/*` 与 `/api/pockode-local/*`（`apiroute.IsLocalOnly`），所以经 relay 不可达；但服务器监听所有网卡，局域网内挡住调用方的是不出本机的 token，relay 的拒绝只是纵深防御（见 [docs/code/authentication.md](../docs/code/authentication.md#the-local-api-uses-a-separate-token)）。

## 边界

✅ **Always**: `go test ./...` + `gofmt -w .` + `crypto/subtle.ConstantTimeCompare` 比较敏感数据

⚠️ **Ask First**: 添加外部依赖（它的许可证会进入发布的第三方声明；`go test ./...` 识别不了它的许可证时会失败，见 [scripts/README.md](../scripts/README.md#notices--third-party-notices)） · 修改认证逻辑 · 更改 API 路由

🚫 **Never**: 硬编码密钥 · 忽略错误 · 直接编辑 `go.sum` · 用裸 `os.WriteFile` 写持久化状态文件（见「持久化写入」）
