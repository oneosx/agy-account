# agy-account

零第三方依赖的 **Go** 多账号切换工具与 **Google Antigravity CLI (`agy`) 原生插件**，支持 **Linux** 与 **macOS**。

## 特性
- **零外部依赖**：纯 Go 标准库实现（`go.mod` 无任何第三方依赖），开箱即用。
- **自动中英文切换**：根据系统语言自动选择中文或英文输出（按 `AGY_ACCOUNT_LANG` → `LC_ALL` → `LC_MESSAGES` → `LANG` → `LANGUAGE` → macOS `AppleLanguages` 顺序检测），覆盖 CLI、Hook、MCP 工具描述与交接摘要；可通过 `AGY_ACCOUNT_LANG=zh|en` 手动覆盖。
- **Linux & macOS 跨平台**：
  - macOS：原生 `/usr/bin/security`（Keychain，`service=gemini`, `account=antigravity`）+ 文件镜像同步；统一通过 `security -i` stdin 写入（含 `-X` 十六进制编码兜底），避免明文暴露在进程参数中。
  - Linux：原生 `secret-tool`（GNOME Keyring / KWallet Secret Service）+ 文件镜像同步；无桌面/无 D-Bus 环境下自动降级到 `0600` 文件镜像。
- **本地加密快照与安全保护**：
  - 账号快照使用 **AES-256-GCM** 加密存储于 `~/.config/agy-account/accounts/<alias>.enc`，跨进程通过 `flock` 文件锁保护 `index.json` 与快照读写安全。
  - 主加密密钥优先托管于系统钥匙串（macOS Keychain / Linux Secret Service），并自动迁移清理旧版明文 `encryption.key`；无桌面环境自动降级为 `0600` 文件（可通过 `AGY_ACCOUNT_KEY_BACKEND=file` 强制指定）。
  - 切换前自动回写已刷新的 OAuth 令牌、自动创建加密备份（支持轮转上限与 `backup restore` 一键恢复），写入失败自动回滚。
- **切号自动重启服务**：
  - 终端执行 `switch` / `next` / `backup restore` 时，若检测到共享 `agy server` 正在运行，默认自动执行 `agy server restart`（可用 `--no-restart`、`--wait-restart` 或 `AGY_ACCOUNT_AUTO_RESTART=0` 控制；支持 `--strict` 在有活跃进程时拒绝切号）。
  - 在 `agy` 对话中通过 MCP 调用 `account_switch` / `account_next` 时，若共享 `agy server` 正在运行，默认在后台脱离排期 `agy server restart --wait`，等当前对话轮次结束后立即自动重启，不打断当前回复。
- **配额缓存、批量刷新与智能轮换**：支持 `usage --all` 串行刷新所有已启用账号的额度摘要并自动恢复原登录态；支持账号禁用/启用、优先级排序、`--min-quota` 阈值与 `--if-low` 按需轮换（`agy-account next` / `continue --next`）。
- **跨设备加密迁移、离线统计 & 环境自检**：内置零依赖 `PBKDF2-HMAC-SHA256 + AES-256-GCM` 的 `export` / `import` 单文件迁移包（TTY 交互输入自动隐藏口令回显）、`stats` / `handoff` 自动聚合 CLI/App/IDE 多目录本地会话记录，以及 `doctor` 一键诊断工具。
- **原生 Antigravity 插件**：打包 `plugin.json`（含 `assets/logo.svg`）+ 语义化斜杠指令 Skills（`/agy-account:list`、`/agy-account:switch`、`/agy-account:next`、`/agy-account:save`、`/agy-account:usage`、`/agy-account:doctor`、`/agy-account:help`）+ `mcp_config.json`（内置零依赖 MCP Stdio Server）+ `hooks.json`（`SessionStart` 展示当前账号与缓存额度）。

## 构建与安装

```bash
# 1. 编译 Linux & macOS (amd64/arm64) 全部二进制
./scripts/build.sh

# 2. 安装命令行工具到 ~/.local/bin/agy-account（可选）
make install-bin

# 3. 作为 agy 插件安装到全局目录 ~/.gemini/config/plugins/agy-account
make install-plugin
# 或直接使用 agy CLI 安装当前目录（装有 Go 时 scripts/run.sh 会在首次调用自动编译）：
agy plugin install .
```

## 常用命令

```bash
# 保存当前已登录的 agy 账号
agy-account save personal --note "个人号"

# 登出并走官方 agy login 登录新账号，登录后自动保存快照
agy-account login work --note "工作号"
agy-account login work --no-browser   # 无浏览器/SSH 环境

# 查看已保存账号、缓存额度与当前生效状态
agy-account list
agy-account status
agy-account doctor                    # 一键自检凭据文件、主密钥托管、权限、钥匙串与服务状态

# 切换账号（自动回写刷新令牌、加密备份并在 agy server 运行时自动重启服务；省略别名时交互选择）
agy-account switch work
agy-account switch                    # 交互式选择账号
agy-account switch work --no-restart  # 跳过自动重启 agy server
agy-account switch work --strict      # 若存在活跃 agy 进程则中止切号

# 按优先级、最低额度阈值与轮换顺序智能切换到下一个可用账号
agy-account next --dry-run                          # 预览推荐账号与原因
agy-account next --group 3p --min-quota 15 --if-low # 仅当当前账号 3p 额度低于 15% 时才切换

# 账号元数据编辑、优先级与禁用/启用管理
agy-account edit work --priority 10 --note "主力号"
agy-account disable old-acct
agy-account enable old-acct

# 离线统计本地会话与 Token 消耗（零网络请求）
agy-account stats --days 7

# 一键切号 + 重启 server + 恢复上一个本地会话继续编码
agy-account continue work
agy-account continue --next           # 自动挑选下一个有余量账号并续接会话
agy-account continue work --model "Gemini 4 Hydrogen"   # 跨套餐切号时顺带指定模型
agy-account continue work -r <conversation-id>          # 恢复指定会话
agy-account continue work --handoff                     # 生成 git+对话交接摘要并用新会话接力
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
```

## 在 `agy` 对话中使用插件
安装并启用插件后：
- 启动新会话时，`SessionStart` Hook 会自动提示当前生效的账号别名与缓存额度。
- 输入 `/agy-account:list`、`/agy-account:switch`、`/agy-account:next`、`/agy-account:save`、`/agy-account:usage`、`/agy-account:doctor`、`/agy-account:help`，或直接用自然语言（如「列出账号 / 切换到下一个可用账号 / 自检状态 / 查额度」），Agent 会自动通过内置 MCP 工具执行操作。
- 若运行了共享 `agy server`，通过 MCP 切号时会自动在后台排期 `agy server restart --wait`（等待当前回复完成后立即重启服务）；独立内嵌模式下退出并重新打开 `agy` 即可生效。
