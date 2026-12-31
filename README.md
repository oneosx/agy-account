# agy-account

零第三方依赖的 **Go** 多账号切换工具与 **Google Antigravity CLI (`agy`) 原生插件**，支持 **Linux** 与 **macOS**。

## 特性
- **零外部依赖**：纯 Go 标准库实现（`go.mod` 无任何第三方依赖），开箱即用。
- **自动中英文切换**：根据系统语言自动选择中文或英文输出（按 `AGY_ACCOUNT_LANG` → `LC_ALL` → `LC_MESSAGES` → `LANG` → `LANGUAGE` → macOS `AppleLanguages` 顺序检测），覆盖 CLI、Hook、MCP 工具描述与交接摘要；可通过 `AGY_ACCOUNT_LANG=zh|en` 手动覆盖。
- **Linux & macOS 跨平台**：
  - macOS：原生 `/usr/bin/security`（Keychain，`service=gemini`, `account=antigravity`）+ 文件镜像同步；统一通过 `security -i` stdin 写入（含 `-X` 十六进制编码兜底），避免明文暴露在进程参数中。
  - Linux：原生 `secret-tool`（GNOME Keyring / KWallet Secret Service）+ 文件镜像同步；没有可用的 Secret Service 提供程序时，自动降级到 `0600` 文件镜像。即使 D-Bus 已运行、没有可启动的提供程序，仍可使用经读回校验的凭据文件；钥匙串锁定或其他访问错误会单独提示。
- **本地加密快照与安全保护**：
  - 账号快照使用 **AES-256-GCM** 加密存储于 `~/.config/agy-account/accounts/<alias>.enc`，跨进程通过 `flock` 文件锁保护 `index.json` 与快照读写安全。
  - 主加密密钥优先托管于系统钥匙串（macOS Keychain / Linux Secret Service），并自动迁移清理旧版明文 `encryption.key`；无桌面环境自动降级为 `0600` 文件（可通过 `AGY_ACCOUNT_KEY_BACKEND=file` 强制指定）。
  - 切换前自动回写已刷新的 OAuth 令牌、自动创建加密备份（支持轮转上限与 `backup restore` 一键恢复），写入失败自动回滚。
- **切号自动重启服务与持久化偏好**：
  - 终端执行 `switch` / `next` / `continue` / `backup restore` 时，若检测到共享 `agy server` 正在运行，默认按保存的重启策略处理：`auto` 立即重启、`wait` 等待活跃轮次结束（`--wait`）、`never` 跳过；可用 `--restart` / `--no-restart` / `--wait-restart` / `--force-restart`、`config --restart auto|wait|never` 或 `AGY_ACCOUNT_AUTO_RESTART=0` 控制；支持 `--strict` 在有活跃进程时拒绝切号。
  - 在 `agy` 对话中通过 MCP/插件调用 `account_switch` / `account_next` 时，`auto` 与 `wait` 都会在后台脱离排期 `agy server restart --wait`，等当前对话轮次结束后自动重启，不打断当前回复（结果状态为 `restart_scheduled`，表示已排期而非已确认重启）。
- **切回上一账号与明确的状态标签**：`switch --back` 在校验上一个已保存别名仍然存在后切回；已在目标账号时为 no-op（`unchanged`）；结果用 `state` 标签区分凭据已写入、重启已确认、仅排期、需重开会话或重启未确认。
- **配额缓存、实测/估算区分与智能轮换**：支持 `usage --all` 串行刷新所有已启用账号的额度摘要并自动恢复原登录态；支持账号禁用/启用、优先级排序、`--min-quota` 阈值与 `--if-low` 按需轮换（`agy-account next` / `continue --next`）。额度展示包含缓存年龄与时间窗口，明确区分实测值（measured）、重置推算估算值（estimated）与过期值（stale）。
- **跨设备加密迁移、离线统计 & 环境自检**：内置零依赖 `PBKDF2-HMAC-SHA256 + AES-256-GCM` 的 `export` / `import` 单文件迁移包（TTY 交互输入自动隐藏口令回显）、`stats` / `handoff` 自动聚合 CLI/App/IDE 多目录本地会话记录，以及 `doctor` 一键诊断工具。
- **Shell 自动补全**：`agy-account completion bash|zsh|fish` 生成补全脚本，兼容 macOS 自带 Bash 3.2、zsh 与 fish；补全只读取本地已保存别名，不访问钥匙串、网络或启动 `agy`。
- **原生 Antigravity 插件**：打包 `plugin.json`（含 `assets/logo.svg`）+ 语义化斜杠指令 Skills（`/agy-account:list`、`/agy-account:switch`、`/agy-account:next`、`/agy-account:save`、`/agy-account:usage`、`/agy-account:doctor`、`/agy-account:help`）+ `mcp_config.json`（内置零依赖 MCP Stdio Server）+ `hooks.json`（`SessionStart` 展示当前账号与缓存额度）。

## 安装

### 方式一：GitHub Releases 预编译（有对应 tag 时最快）
发布工作流 `.github/workflows/release.yml` 仅在推送 `v*` tag 时触发；它运行测试、构建四个平台二进制并打包以下资产：

- 裸二进制：`agy-account-linux-amd64`、`agy-account-linux-arm64`、`agy-account-darwin-amd64`、`agy-account-darwin-arm64`
- 插件包：`agy-account-plugin-<tag>.zip`（解压得到 `agy-account/` 目录，内含 `plugin.json`、`mcp_config.json`、`hooks.json`、`skills/`、`scripts/`、`assets/` 与 `bin/` 下四个平台二进制）
- 校验文件：`checksums.txt`（`sha256sum` 格式，列出上述二进制与插件 zip）

> 注意：**只有存在对应 `v*` tag 且 GitHub Release 已发布上述资产时，才能使用此方式。** 如果当前是源码检出、`git tag -l 'v*'` 没有输出，或 Release 尚未发布，请不要假定某个版本已有发布包，直接使用下方的源码构建方式。请将示例中的 `vX.Y.Z` 替换为实际存在的 tag。

下载并校验 CLI 二进制（以 macOS arm64 为例；Linux 请替换为 `agy-account-linux-amd64` / `agy-account-linux-arm64`）：

```bash
TAG=vX.Y.Z   # 替换为实际存在的 tag
ASSET=agy-account-darwin-arm64
BASE="https://github.com/oneosx/agy-account/releases/download/${TAG}"

curl -fLO "${BASE}/${ASSET}"
curl -fLO "${BASE}/checksums.txt"

# 只校验已下载的资产（macOS 用 shasum，Linux 用 sha256sum）
grep " ${ASSET}$" checksums.txt | shasum -a 256 -c -    # macOS
# grep " ${ASSET}$" checksums.txt | sha256sum -c -      # Linux

chmod +x "${ASSET}"
mkdir -p "$HOME/.local/bin"
mv "${ASSET}" "$HOME/.local/bin/agy-account"
agy-account version
```

安装插件包（同样先校验 zip）：

```bash
curl -fLO "${BASE}/agy-account-plugin-${TAG}.zip"
grep " agy-account-plugin-${TAG}.zip$" checksums.txt | shasum -a 256 -c -
unzip -q "agy-account-plugin-${TAG}.zip" -d "$HOME/.gemini/config/plugins"
# 解压后插件目录为 ~/.gemini/config/plugins/agy-account/
```

### 方式二：从源码构建（没有可用 tag/Release 或需要自编译）
源码构建不依赖任何 Release/tag，始终可用；需要 Go 1.24+（见 `go.mod`）。

```bash
# 在仓库根目录执行（当前源码检出或 git clone 后）
./scripts/build.sh              # 构建 linux/darwin × amd64/arm64 到 bin/，并复制宿主平台二进制为 bin/agy-account
make install-bin                # 安装 CLI 到 ~/.local/bin/agy-account（可用 INSTALL_BIN=... 覆盖）
make install-plugin             # 构建并安装插件到 ~/.gemini/config/plugins/agy-account
# 或者直接使用 agy CLI 从源码目录安装插件（装有 Go 且无预编译二进制时 scripts/run.sh 会首次自动编译）
agy plugin install .
```

- `./scripts/build.sh` 默认目标为 `linux/amd64 linux/arm64 darwin/amd64 darwin/arm64`，可用 `TARGETS="darwin/arm64"` 覆盖。
- `make install-bin` 默认 `INSTALL_BIN=$(HOME)/.local/bin/agy-account`；`make install-plugin` 默认 `PLUGIN_DIR=$(HOME)/.gemini/config/plugins/agy-account`。
- 可选：`make validate`（即 `agy plugin validate --strict .`）校验插件结构。

### 版本兼容与安装一致性
- 发布 tag `vX.Y.Z`、`plugin.json` 的 `version` 与 `agy-account version` 输出的版本应保持一致；请让 CLI 与插件来自同一个 tag 或同一次源码构建，避免混用旧版 `~/.local/bin/agy-account` 与新插件。
- 插件入口 `scripts/run.sh`（供 Hook 与 MCP 使用）按以下顺序选择二进制：
  1. 插件目录 `bin/agy-account-<os>-<arch>`
  2. 插件目录 `bin/agy-account`
  3. `PATH` 中的 `agy-account`
  4. 若插件目录是源码检出且系统有 Go，则自动编译到 `bin/` 后执行
  因此 Release 插件 zip 自带匹配版本的二进制，不会误用 PATH 中不同版本的 CLI；从源码执行 `agy plugin install .` 时，建议先 `./scripts/build.sh` 或使用 `make install-plugin`，或确认 PATH 中的 `agy-account` 与插件版本一致。Hook 在二进制缺失时保持 fail-open（输出 `{}`），不会阻塞 `agy` 启动。
- 使用 `agy-account version`、`agy-account status`、`agy-account doctor` 核对版本、平台、钥匙串与存储/服务状态；插件版本见 `plugin.json`。支持平台为 Linux/macOS（amd64/arm64）。

## 常用命令

```bash
# 保存当前已登录的 agy 账号
agy-account save personal --note "个人号"

# 登出并走官方 agy login 登录新账号，登录后自动保存快照
agy-account login work --note "工作号"
agy-account login work --no-browser   # 无浏览器/SSH 环境

# 查看已保存账号、缓存额度与当前生效状态（--verbose 显示指纹列）
agy-account list
agy-account list --verbose
agy-account status
agy-account doctor                    # 一键自检凭据文件、主密钥托管、权限、钥匙串与服务状态

# 切换账号（自动回写刷新令牌、加密备份并在 agy server 运行时按重启策略处理；省略别名时交互选择）
agy-account switch work
agy-account switch                    # 交互式选择账号
agy-account switch --back             # 切回上一个已验证仍存在的已保存账号
agy-account switch work --no-restart  # 跳过自动重启 agy server
agy-account switch work --strict      # 若存在活跃 agy 进程则中止切号

# 持久化偏好：默认配额分组、最低额度阈值与重启策略
agy-account config                                   # 查看当前偏好与生效重启策略
agy-account config --group 3p --min-quota 15 --restart wait
agy-account config --group all --min-quota 0 --restart auto
agy-account config --reset                           # 恢复默认（group=all, min-quota=0, restart=auto）
agy-account config --json

# 按优先级、最低额度阈值与轮换顺序智能切换到下一个可用账号
agy-account next --dry-run                          # 预览推荐账号与原因
agy-account next --group 3p --min-quota 15 --if-low # 仅当当前账号 3p 额度低于 15% 时才切换
agy-account next                                    # 省略参数时使用 config 保存的 group/min-quota/restart

# 账号元数据编辑、优先级与禁用/启用管理
agy-account edit work --priority 10 --note "主力号"
agy-account disable old-acct
agy-account enable old-acct

# 离线统计本地会话与 Token 消耗（零网络请求；结果为本地估算）
agy-account stats --days 7

# 一键切号 + 重启 server + 恢复上一个本地会话继续编码
agy-account continue work
agy-account continue --next           # 自动挑选下一个有余量账号并续接会话
agy-account continue work --model "Gemini 4 Hydrogen"   # 跨套餐切号时顺带指定模型
agy-account continue work -r <conversation-id>          # 恢复指定会话
agy-account continue work --handoff                     # 生成 git+对话交接摘要并用新会话接力
agy-account continue work --wait-restart                # 等待活跃对话结束后再重启 agy server
agy-account continue work --dry-run                     # 仅预览切换与启动命令

# 备份管理与跨设备加密迁移
agy-account backup list
agy-account backup restore latest --save-as recovered
agy-account export ./agy-accounts.enc
agy-account import ./agy-accounts.enc --overwrite

# 单独生成本地编码交接摘要（~/.config/agy-account/handoffs/）
agy-account handoff --target work

# 查看并缓存额度（支持 --all 串行刷新全部已启用账号）/ 重命名 / 删除
agy-account usage --json
agy-account usage --all
agy-account rename work corp
agy-account remove old-test

# 生成 Shell 补全脚本（详见“Shell 自动补全”）
agy-account completion bash
agy-account completion zsh
agy-account completion fish
```

## 偏好设置与重启策略（`config`）

`agy-account config` 用于查看或持久化非敏感默认值，保存在 `~/.config/agy-account/preferences.json`（若设置 `AGY_ACCOUNT_HOME` 则位于其下，权限 `0600`）：

```bash
agy-account config [--group gemini|3p|all] [--min-quota N] [--restart auto|wait|never] [--reset] [--json]
```

- 不带设置参数：仅显示当前保存的 `group`、`min_quota`、`restart`、实际生效的重启策略与配置文件路径。
- 设置参数可组合；`--min-quota` 范围为 `0`–`100`；`--reset` 与 `--group`/`--min-quota`/`--restart` 互斥，会删除偏好文件并恢复内置默认值。
- 内置默认值：`group=all`、`min_quota=0`、`restart=auto`。若偏好文件损坏，命令会提示运行 `agy-account config --reset` 恢复默认。
- **优先级：显式命令行 flags > 受支持的环境变量 > 保存的偏好设置 > 内置默认值。**
  - 当前支持覆盖重启策略的环境变量是 `AGY_ACCOUNT_AUTO_RESTART`：设为 `0`/`false`/`no`/`off` 等价于 `never`；设为其他非空值等价于 `auto`（会覆盖保存的 `wait`/`never`）；未设置时使用保存的 `restart` 偏好。
  - 显式 flags（如 `--group`、`--min-quota`、`--restart`、`--no-restart`、`--wait-restart`、`--force-restart`）始终覆盖环境变量与保存值。
  - `next`、`continue --next` 与交互选择器在省略 `--group`/`--min-quota` 时使用保存的偏好；`switch`、`next`、`continue`、`backup restore` 在省略重启 flags 时使用保存的 `restart` 偏好（并受 `AGY_ACCOUNT_AUTO_RESTART` 覆盖）。
- **CLI 重启行为**（共享 `agy server` 正在运行时）：
  - `auto`：立即执行 `agy server restart`；`--force-restart` 会传递 `--force`。
  - `wait`：执行 `agy server restart --wait`，等待活跃对话轮次结束后再重启。
  - `never`：跳过重启，仅提示重开活跃 `agy` 会话。
  - 若未检测到共享服务运行，不会额外启动服务；结果会提示退出并重开活跃 `agy` 会话。
- **插件/MCP 重启行为**：`auto` 与 `wait` 都会在后台脱离排期 `agy server restart --wait`，不打断当前回复（结果状态为 `restart_scheduled`，表示已排期/等待中）；`never` 或显式 `restart_server: false` 跳过；`force_restart: true` 强制执行。`AGY_ACCOUNT_AUTO_RESTART=0` 同样会临时关闭自动重启。

## 切换回上一账号与状态标签（`switch --back`）

```bash
agy-account switch --back
agy-account switch --back --json
agy-account switch --back --dry-run   # 预览将回到的账号，不修改登录态
```

- `--back` 会切回上一次切换前确认过的已保存账号。重命名会同步更新回切目标；目标被移除或无法确认时会显式拒绝，不会猜测。
- `--back` 与显式别名互斥，不能同时传入 `--back` 和账号别名。
- 若当前已经处于目标账号，执行 **no-op**：不重写凭据、不创建无意义变更、不触发重启，输出无变更提示（如 `No change: already using ...` / `无变更：当前已在使用 ...`），状态为 `unchanged`（`--json` 中 `noop` 为 `true`）。
- 切换结果通过 `state` 标签明确区分实际发生了什么：

| `state` 标签 | 含义 |
| --- | --- |
| `unchanged` | no-op：凭据未变更，无需重启 |
| `credentials_written` | 凭据已写入；未涉及或未确认共享服务重启（如独立模式/无需重启） |
| `restart_scheduled` | 已排期后台 `agy server restart --wait`（pending，常见于插件/MCP 延迟重启） |
| `restarted` | 已执行并确认共享 `agy server` 重启 |
| `reopen_required` | 凭据已写入但未重启共享服务；请退出并重开活跃 `agy` 会话 |
| `unconfirmed` | 凭据读取或服务重启仍有未确认项；请先查看警告，检查 `agy-account status` 或 `agy server status` |

CLI 会输出状态标签（如 `State: <label>` / `结果状态: <label>`）；插件/MCP 摘要会区分凭据已写入/未变更，以及服务重启已确认/仅排期/需重开/未确认，避免把未验证的重启当作已完成。`switch --back` 同样支持 `--restart`/`--no-restart`/`--wait-restart`/`--force-restart`/`--strict`/`--json`，并遵循重启偏好与环境变量。

## 配额：实测值 vs 估算值

- **实测（measured）**：`agy-account usage` 或 `agy-account usage --all` 调用 `agy usage --json` 并缓存结果；`list`、`usage`、`next --dry-run` 与插件会展示模型组全名、时间窗口（5-hour、weekly 等）、重置倒计时及缓存年龄（例如 `measured 5m ago`）。
- **估算（estimated）**：如果缓存中的重置时间已经过去，工具会推算额度已恢复，但会明确标记为 `reset passed (was X%); est. 100% unverified`，不会当作实测的 100%。内部 `QuotaFreshness` 区分 `measured`、`estimated`、`stale`、`stale_estimated` 与 `unchecked`。
- **过期/未知（stale/unchecked）**：缓存过旧或测量时间未知时显示 `stale (...)`；从未检查过显示 `never checked` / `尚未检查`。不要把过期缓存当作实时额度，可运行 `agy-account usage`（当前账号）或 `agy-account usage --all`（所有已启用账号）刷新。
- **阈值判断**：估算、过期和未查询的额度不视为达到阈值。如果没有替代账号的实测值达到 `--min-quota`，`next` 不会切换；`--if-low` 在当前账号或其额度未确认时也不会切换。可先刷新额度，或明确指定要切换的账号。
- `usage --all` 会串行切换刷新所有已启用账号并恢复原登录态；检测到活跃 `agy` 进程时默认拒绝执行（`--force` 可强制执行），避免凭据被并发覆盖。
- `stats` 的会话数、提问/回复/工具调用与 token 数是基于本地 transcript 的**离线估算**，不代表账号或网络实测用量。

## 取消、回滚与恢复

- **交互选择取消**：`switch`/`continue` 省略别名或首次无账号时的引导菜单支持序号、别名或唯一前缀；输入 `q`/`quit`/`cancel`/`exit` 或按 Ctrl-C 可取消，取消后输出 `已取消选择` / `Canceled.`，不会修改凭据。非交互 stdin 未提供选择时会返回明确错误并提示传入别名或在交互终端运行。
- **信号与中断**：Ctrl-C/SIGTERM 会取消等待中的切号、登录与批量刷新；已开始修改凭据的操作会先尝试恢复原本地登录态。强制杀进程（SIGKILL）或断电无法自动回滚，请使用最近一次操作生成的安全备份。
- **`login` 恢复**：先备份并暂时清除本地登录态，再执行官方 `agy login`。取消、登录失败或保存失败时会尝试恢复原登录态；若恢复失败，错误会给出准确的备份名称。无桌面/SSH 环境会自动传递 `--no-browser`。
- **`switch` 回滚**：切换前自动创建加密安全备份；写入实时凭据失败时自动回滚到之前的实时凭据；若更新活动别名失败也会恢复实时凭据。检测到活跃 `agy` 进程时会给出警告（`--strict` 直接中止切号），避免旧会话并发回写覆盖令牌。
- **备份恢复**：`agy-account backup list` 查看加密备份；`agy-account backup restore [文件名|latest] [--save-as <alias>]` 恢复（恢复前还会再创建安全备份；目标不存在时会列出可用备份）；`--save-as` 会把恢复的凭据同时保存为指定别名；省略重启 flags 时遵循保存的重启偏好。
- **`continue` 失败恢复**：切号成功但启动 `agy` 失败时，会输出已选账号、切换结果/状态以及 `Retry: <命令>`；可重跑打印的命令或重新执行 `agy-account continue ...`。`--dry-run` 仅预览计划，不修改凭据也不启动 `agy`。
- **批量刷新恢复**：`usage --all` 无论成功、失败或取消都会尽力恢复原登录态；若恢复失败会输出警告。
- **诊断与重试**：遇到 `unconfirmed` 或瞬时失败时，先重试原命令，或运行 `agy server status` / `agy-account status` / `agy-account doctor` 验证当前状态。

## Shell 自动补全

`agy-account completion bash|zsh|fish` 输出对应 shell 的补全脚本；脚本通过内部命令 `agy-account __complete [words up to cursor, last partial or empty]` 获取候选（每行一个）。补全只通过 `store.Open("").List()` 读取本地 `index.json` 中已保存的账号别名，**不访问系统钥匙串、不发起网络请求、不启动 `agy`、不修改凭据或偏好**。

补全覆盖静态子命令、命令别名（`ls`、`use`、`resume`、`backups`、`rm`/`delete`、`mv`）、`backup list|ls|restore` 子命令、`config` 词汇（`--group gemini|3p|all`、`--restart auto|wait|never`）、`--target`/`--aliases` 的账号别名以及常用 flags。

Bash（兼容 macOS 自带 Bash 3.2）：

```bash
# ~/.bashrc
eval "$(agy-account completion bash)"

# 或者写入 bash-completion 目录（需已加载 bash-completion）
agy-account completion bash > ~/.local/share/bash-completion/completions/agy-account
```

Zsh（需先加载 `compinit`）：

```bash
# ~/.zshrc
autoload -Uz compinit && compinit
eval "$(agy-account completion zsh)"

# 或者作为 fpath 自动加载文件（文件名必须是 _agy_account）：
# 先在 ~/.zshrc 中：fpath=(~/.zfunc $fpath); autoload -Uz compinit && compinit
agy-account completion zsh > ~/.zfunc/_agy_account
```

Fish：

```bash
# 持久化到 Fish 补全目录（新会话自动加载）
agy-account completion fish > ~/.config/fish/completions/agy-account.fish

# 或当前会话立即生效
agy-account completion fish | source
```

使用示例：`agy-account sw<TAB>`、`agy-account switch <TAB>`、`agy-account config --group <TAB>`、`agy-account config --restart=<TAB>`、`agy-account backup <TAB>`、`agy-account backup restore <TAB>`。

## 在 `agy` 对话中使用插件
安装并启用插件后：
- 启动新会话时，`SessionStart` Hook 会自动提示当前生效账号的别名与缓存额度（区分实际实时匹配账号与上次记录的活动别名；无匹配时不会误报）。
- 输入 `/agy-account:list`、`/agy-account:switch`、`/agy-account:next`、`/agy-account:save`、`/agy-account:usage`、`/agy-account:doctor`、`/agy-account:help`，或直接用自然语言（如「列出账号 / 切换到下一个可用账号 / 切回上一个账号 / 自检状态 / 查额度」），Agent 会自动通过内置 MCP 工具执行操作。
- 支持 `account_switch` 的 `back=true` 切回上一账号（与 `alias` 互斥）；省略 `group`/`min_quota`/重启参数时使用保存的偏好，显式参数优先。
- 若运行了共享 `agy server`，通过 MCP 切号时会自动在后台排期 `agy server restart --wait`（等待当前回复完成后立即重启服务；结果状态 `restart_scheduled` 表示已排期而非已确认重启）；独立内嵌模式下退出并重新打开 `agy` 即可生效。
