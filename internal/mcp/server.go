package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

const (
	defaultProtocolVersion = "2025-03-26"
	serverName             = "agy-account"
	maxScannerTokenSize    = 4 * 1024 * 1024
)

// Server implements a zero-dependency stdio MCP (JSON-RPC 2.0) server.
type Server struct {
	svc     *service.Service
	version string
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// NewServer creates a new MCP server backed by svc.
func NewServer(svc *service.Service, version string) *Server {
	return &Server{
		svc:     svc,
		version: version,
	}
}

// Serve runs the newline-delimited JSON-RPC loop over r and w until EOF or ctx cancellation.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxScannerTokenSize)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = encoder.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error: &rpcError{
					Code:    -32700,
					Message: "parse error: " + err.Error(),
				},
			})
			continue
		}

		// JSON-RPC notifications have no ID and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.handleRequest(ctx, req)
		if err := encoder.Encode(resp); err != nil {
			return fmt.Errorf("writing rpc response: %w", err)
		}
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("reading rpc stdin: %w", err)
	}
	return nil
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return s.handleInitialize(req)
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.toolDefinitions(),
			},
		}
	case "tools/call":
		return s.handleToolCall(ctx, req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error: &rpcError{
				Code:    -32601,
				Message: fmt.Sprintf("method not found: %q", req.Method),
			},
		}
	}
}

func (s *Server) handleInitialize(req rpcRequest) rpcResponse {
	protocolVersion := defaultProtocolVersion
	if len(req.Params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(req.Params, &p); err == nil && p.ProtocolVersion != "" {
			protocolVersion = p.ProtocolVersion
		}
	}

	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    serverName,
				"version": s.version,
			},
		},
	}
}

func (s *Server) toolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name: "account_list",
			Description: i18n.T(
				"List all saved Antigravity CLI account profiles, distinguishing the actual live account from the last-recorded active alias, with human-readable cached quota age/windows.",
				"列出所有已保存的 Antigravity CLI 账号配置，区分实际生效账号与上次记录的活动别名，并展示可读的缓存额度时效与窗口。",
			),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_status",
			Description: i18n.T(
				"Inspect current Antigravity login state, distinguishing the actual live account from the last-recorded active alias, plus keyring availability and agy server status.",
				"检查当前 Antigravity 登录状态，区分实际生效账号与上次记录的活动别名，并查看钥匙串可用性及 agy server 状态。",
			),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_save",
			Description: i18n.T(
				"Encrypt and save the currently signed-in agy CLI credentials under an alias.",
				"将当前已登录的 agy CLI 凭据加密保存为指定别名。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Profile alias (e.g., personal, work, test).", "账号别名（如 personal、work、test）。"),
					},
					"email": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional email label if not auto-detected from token metadata.", "可选邮箱标签（若未能自动识别）。"),
					},
					"note": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional short note (e.g., team plan or workspace).", "可选简短备注（如套餐或用途）。"),
					},
				},
				"required":             []string{"alias"},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_switch",
			Description: i18n.T(
				"Switch live agy CLI credentials to a saved alias, or switch back to the previous account with back=true (automatically creates an encrypted backup first).",
				"将当前 agy CLI 凭据切换到指定已保存别名，或通过 back=true 切回上一个账号（切换前自动加密备份当前凭据）。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Saved profile alias to activate. Mutually exclusive with back=true.", "要激活的已保存账号别名，与 back=true 互斥。"),
					},
					"back": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Switch back to the previous saved account. Mutually exclusive with alias.", "切回上一个已保存账号，与 alias 互斥。"),
					},
					"restart_server": map[string]any{
						"type": "boolean",
						"description": i18n.T(
							"When omitted, uses the persistent restart preference (auto/wait both schedule a safe background `agy server restart --wait` in MCP so the current reply is not interrupted). Pass false to skip restart.",
							"省略时使用持久化的重启偏好（在 MCP 中 auto/wait 都会在后台排期安全的 `agy server restart --wait`，避免打断当前回复）；传入 false 可跳过重启。",
						),
					},
					"force_restart": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Force immediate `agy server restart --force` instead of waiting for active turns.", "立即执行 `agy server restart --force` 强行重启（可能中断当前对话）。"),
					},
					"strict": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Abort switching if any active agy CLI process is detected.", "检测到任何活跃 agy CLI 进程时中止切号。"),
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_usage",
			Description: i18n.T(
				"Query current account quota usage via `agy usage --json`, cache the summary locally, and include a human-readable quota display with cache age, windows, and estimated vs measured values.",
				"通过 `agy usage --json` 查询当前账号配额使用情况并自动缓存摘要，同时提供包含缓存时效、时间窗口及估算/实测区分的可读额度展示。",
			),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_next",
			Description: i18n.T(
				"Recommend or switch to the next enabled saved account based on priority, cached quota threshold, and LRU rotation.",
				"按优先级、缓存额度阈值与轮换顺序推荐或切换到下一个已启用的可用账号。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional quota group filter: gemini or 3p/claude. Uses the persistent preference default when omitted.", "可选配额分组过滤：gemini 或 3p/claude；省略时使用持久化偏好默认值。"),
					},
					"min_quota": map[string]any{
						"type":        "integer",
						"description": i18n.T("Minimum remaining quota percentage threshold (0-100). Uses the persistent preference default when omitted; an explicit value (including 0) wins.", "最低剩余额度百分比阈值（0-100）；省略时使用持久化偏好默认值，显式值（包括 0）优先。"),
					},
					"only_if_low": map[string]any{
						"type":        "boolean",
						"description": i18n.T("If true, skip switching when current account still meets min_quota.", "为 true 时，仅在当前账号低于 min_quota 阈值时才切换。"),
					},
					"apply": map[string]any{
						"type":        "boolean",
						"description": i18n.T("If true, immediately switch to the selected account; if false (default), preview only and make no changes.", "为 true 时立即切换到推荐账号；为 false（默认）时仅预览推荐结果且不做任何修改。"),
					},
					"restart_server": map[string]any{
						"type":        "boolean",
						"description": i18n.T("When omitted, uses the persistent restart preference (auto/wait both defer via background `agy server restart --wait` in MCP). Pass false to skip restart.", "省略时使用持久化的重启偏好（在 MCP 中 auto/wait 都会通过后台 `agy server restart --wait` 延迟重启）；传入 false 可跳过重启。"),
					},
					"force_restart": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Force immediate `agy server restart --force` when apply is true.", "当 apply 为 true 时立即执行 `agy server restart --force`。"),
					},
					"strict": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Abort switching when apply is true if active agy CLI processes are detected.", "当 apply 为 true 且检测到活跃 agy CLI 进程时中止切号。"),
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_edit",
			Description: i18n.T(
				"Edit non-secret metadata on a saved account: note, email, rotation priority, or disabled state.",
				"编辑已保存账号的备注、邮箱、轮换优先级或禁用状态。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Saved profile alias to update.", "要修改的账号别名。"),
					},
					"email": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional new email label.", "可选新邮箱标签。"),
					},
					"note": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional new note.", "可选新备注。"),
					},
					"priority": map[string]any{
						"type":        "integer",
						"description": i18n.T("Optional rotation priority (higher is preferred first).", "可选轮换优先级（数值越大越优先）。"),
					},
					"disabled": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Optional flag to disable or re-enable the account in smart rotation.", "可选是否禁用该账号（禁用后智能轮换将跳过）。"),
					},
				},
				"required":             []string{"alias"},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_stats",
			Description: i18n.T(
				"Compute purely offline local session, turn, tool-call, and approximate token usage stats from brain transcripts (zero API calls).",
				"纯离线统计本地 brain 会话记录中的会话数、对话轮次、工具调用与估算 Token 消耗（零网络请求）。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"days": map[string]any{
						"type":        "integer",
						"description": i18n.T("Recent days to aggregate (default 7; 0 for all time).", "统计最近天数（默认 7；0 表示全部）。"),
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_doctor",
			Description: i18n.T(
				"Run diagnostics across agy binary, credential layers, file shadowing, store permissions, and server status.",
				"自检 agy 可执行文件、凭据存储层、文件冲突、密钥权限与后台服务状态。",
			),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_backups",
			Description: i18n.T(
				"List encrypted safety backups automatically created before account switches.",
				"列出切号前自动创建的本地加密备份文件。",
			),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_remove",
			Description: i18n.T(
				"Delete a saved encrypted account profile by alias.",
				"按别名删除本地加密保存的账号快照。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Saved profile alias to delete.", "要删除的账号别名。"),
					},
				},
				"required":             []string{"alias"},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_handoff",
			Description: i18n.T(
				"Generate a local markdown handoff summary (git status/diff stat + recent conversation messages) so another account can smoothly continue coding progress.",
				"生成本地 Markdown 交接摘要（包含 git 状态/改动统计与最近对话），便于切换账号后继续编码进度。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target_alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional target account alias to record in the handoff header.", "可选目标账号别名，记录在交接文档头部。"),
					},
					"conversation_id": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional specific conversation ID; defaults to the latest local conversation.", "可选指定会话 ID，默认取最近一次本地会话。"),
					},
					"output_path": map[string]any{
						"type":        "string",
						"description": i18n.T("Optional custom output markdown path.", "可选自定义输出文件路径。"),
					},
					"max_messages": map[string]any{
						"type":        "integer",
						"description": i18n.T("Maximum number of recent user/assistant messages to include (default 10).", "最多包含的最近对话消息条数（默认 10）。"),
					},
				},
				"additionalProperties": false,
			},
		},
	}
}

func (s *Server) handleToolCall(ctx context.Context, req rpcRequest) rpcResponse {
	var params callToolParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error: &rpcError{
				Code:    -32602,
				Message: "invalid params: " + err.Error(),
			},
		}
	}

	result := s.dispatchTool(ctx, params.Name, params.Arguments)
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	}
}

func (s *Server) dispatchTool(ctx context.Context, name string, rawArgs json.RawMessage) callToolResult {
	switch name {
	case "account_list":
		res, err := s.svc.List(ctx)
		if err != nil {
			return errorResult(err)
		}
		return jsonResultWithSummary(res, summarizeListResult(res, time.Now().UTC()))

	case "account_status":
		res, err := s.svc.Status(ctx)
		if err != nil {
			return errorResult(err)
		}
		return jsonResultWithSummary(res, summarizeStatusResult(res))

	case "account_save":
		var args struct {
			Alias string `json:"alias"`
			Email string `json:"email"`
			Note  string `json:"note"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errorResult(fmt.Errorf("invalid arguments: %w", err))
		}
		meta, warnings, err := s.svc.SaveCurrent(ctx, args.Alias, args.Email, args.Note)
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(map[string]any{
			"saved":    meta,
			"warnings": warnings,
		})

	case "account_switch":
		var args struct {
			Alias         string `json:"alias"`
			Back          bool   `json:"back"`
			RestartServer *bool  `json:"restart_server"`
			ForceRestart  bool   `json:"force_restart"`
			Strict        bool   `json:"strict"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errorResult(fmt.Errorf("invalid arguments: %w", err))
		}
		targetAlias, err := resolveSwitchTarget(args.Alias, args.Back)
		if err != nil {
			return errorResult(err)
		}
		prefs, err := s.loadPreferences()
		if err != nil {
			return errorResult(err)
		}
		switchOpts := buildMCPSwitchOptionsForMode(args.RestartServer, args.ForceRestart, args.Strict, prefs.RestartMode())
		if args.Back {
			switchOpts.Back = true
		}
		res, err := s.svc.Switch(ctx, targetAlias, switchOpts)
		if err != nil {
			return errorResult(err)
		}
		return jsonResultWithSummary(res, summarizeSwitchResult(res))

	case "account_usage":
		out, quota, owner, err := s.svc.Usage(ctx, true)
		if err != nil {
			return errorResult(err)
		}
		summary := summarizeQuotaUsage(owner, quota, time.Now().UTC())
		if summary == "" {
			return callToolResult{
				Content: []toolContent{{Type: "text", Text: out}},
			}
		}
		return callToolResult{
			Content: []toolContent{
				{Type: "text", Text: out},
				{Type: "text", Text: summary},
			},
		}

	case "account_next":
		var args struct {
			Group         *string `json:"group"`
			MinQuota      *int    `json:"min_quota"`
			OnlyIfLow     bool    `json:"only_if_low"`
			Apply         bool    `json:"apply"`
			RestartServer *bool   `json:"restart_server"`
			ForceRestart  bool    `json:"force_restart"`
			Strict        bool    `json:"strict"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return errorResult(fmt.Errorf("invalid arguments: %w", err))
			}
		}
		prefs, err := s.loadPreferences()
		if err != nil {
			return errorResult(err)
		}
		nextOpts := buildMCPNextOptions(args.Group, args.MinQuota, args.OnlyIfLow, prefs)
		switchOpts := buildMCPSwitchOptionsForMode(args.RestartServer, args.ForceRestart, args.Strict, prefs.RestartMode())
		res, err := s.svc.SwitchNext(ctx, nextOpts, switchOpts, !args.Apply)
		if err != nil {
			return errorResult(err)
		}
		return jsonResultWithSummary(res, summarizeNextResult(res, s.quotaSnapshots(), time.Now().UTC()))

	case "account_edit":
		var args struct {
			Alias    string  `json:"alias"`
			Email    *string `json:"email"`
			Note     *string `json:"note"`
			Priority *int    `json:"priority"`
			Disabled *bool   `json:"disabled"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errorResult(fmt.Errorf("invalid arguments: %w", err))
		}
		meta, err := s.svc.EditAccount(args.Alias, store.MetaPatch{
			Email:    args.Email,
			Note:     args.Note,
			Priority: args.Priority,
			Disabled: args.Disabled,
		})
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(meta)

	case "account_stats":
		var args struct {
			Days *int `json:"days"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return errorResult(fmt.Errorf("invalid arguments: %w", err))
			}
		}
		days := 7
		if args.Days != nil {
			days = *args.Days
		}
		report, err := s.svc.LocalStats(days)
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(report)

	case "account_doctor":
		report, err := s.svc.Doctor(ctx)
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(report)

	case "account_backups":
		backups, err := s.svc.ListBackups()
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(map[string]any{
			"backups": backups,
		})

	case "account_remove":
		var args struct {
			Alias string `json:"alias"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errorResult(fmt.Errorf("invalid arguments: %w", err))
		}
		if err := s.svc.Store.Remove(args.Alias); err != nil {
			return errorResult(err)
		}
		return jsonResult(map[string]any{
			"removed": args.Alias,
		})

	case "account_handoff":
		var args struct {
			TargetAlias    string `json:"target_alias"`
			ConversationID string `json:"conversation_id"`
			OutputPath     string `json:"output_path"`
			MaxMessages    int    `json:"max_messages"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return errorResult(fmt.Errorf("invalid arguments: %w", err))
			}
		}
		res, err := s.svc.Handoff(ctx, service.HandoffOptions{
			ConversationID: args.ConversationID,
			TargetAlias:    args.TargetAlias,
			OutputPath:     args.OutputPath,
			MaxMessages:    args.MaxMessages,
		})
		if err != nil {
			return errorResult(err)
		}
		nextCmd := "agy -c"
		if args.TargetAlias != "" {
			nextCmd = fmt.Sprintf("agy-account continue %s --handoff", args.TargetAlias)
		}
		return jsonResult(map[string]any{
			"handoff":      res,
			"next_command": nextCmd,
		})

	default:
		return errorResult(fmt.Errorf("unknown tool %q", name))
	}
}

func buildMCPSwitchOptions(restartServer *bool, forceRestart, strict bool) service.SwitchOptions {
	return buildMCPSwitchOptionsForMode(restartServer, forceRestart, strict, preferences.RestartAuto)
}

func buildMCPSwitchOptionsForMode(restartServer *bool, forceRestart, strict bool, restartMode string) service.SwitchOptions {
	if forceRestart {
		return service.SwitchOptions{
			RestartServer: true,
			ForceRestart:  true,
			Strict:        strict,
		}
	}
	if restartServer != nil {
		if !*restartServer {
			return service.SwitchOptions{Strict: strict}
		}
		return service.SwitchOptions{
			DeferRestart: true,
			Strict:       strict,
		}
	}
	if restartMode == preferences.RestartNever {
		return service.SwitchOptions{Strict: strict}
	}
	// Both auto/default and wait defer via background `agy server restart --wait`
	// so an in-progress MCP reply is never interrupted.
	return service.SwitchOptions{
		DeferRestart: true,
		Strict:       strict,
	}
}

func buildMCPNextOptions(group *string, minQuota *int, onlyIfLow bool, prefs preferences.Settings) service.NextOptions {
	opts := service.NextOptions{
		Group:     prefs.Group,
		MinQuota:  prefs.MinQuota,
		OnlyIfLow: onlyIfLow,
	}
	if group != nil {
		opts.Group = *group
	}
	if minQuota != nil {
		opts.MinQuota = *minQuota
	}
	return opts
}

func resolveSwitchTarget(alias string, back bool) (string, error) {
	trimmed := strings.TrimSpace(alias)
	if back {
		if trimmed != "" {
			return "", errors.New(i18n.T(
				"alias and back are mutually exclusive; provide either alias or back=true",
				"alias 与 back 互斥，请只提供 alias 或 back=true 其中之一",
			))
		}
		return "", nil
	}
	if trimmed == "" {
		return "", errors.New(i18n.T(
			"alias is required unless back=true",
			"除非使用 back=true，否则必须提供 alias",
		))
	}
	return trimmed, nil
}

func (s *Server) loadPreferences() (preferences.Settings, error) {
	baseDir := ""
	if s != nil && s.svc != nil && s.svc.Store != nil {
		baseDir = s.svc.Store.BaseDir
	}
	settings, err := preferences.Load(baseDir)
	if err != nil {
		return preferences.Settings{}, fmt.Errorf("loading preferences: %w", err)
	}
	return settings, nil
}

func (s *Server) quotaSnapshots() map[string]*store.QuotaSnapshot {
	if s == nil || s.svc == nil || s.svc.Store == nil {
		return nil
	}
	accounts, _, err := s.svc.Store.List()
	if err != nil {
		return nil
	}
	out := make(map[string]*store.QuotaSnapshot, len(accounts))
	for _, acc := range accounts {
		out[acc.Alias] = acc.Quota
	}
	return out
}

func jsonResultWithSummary(v any, summary string) callToolResult {
	res := jsonResult(v)
	summary = strings.TrimSpace(summary)
	if summary != "" {
		res.Content = append(res.Content, toolContent{Type: "text", Text: summary})
	}
	return res
}

func summarizeListResult(res *service.ListResult, now time.Time) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	recorded := strings.TrimSpace(res.ActiveAlias)
	fmt.Fprintf(&b, "%s: %s\n", i18n.T("Actual live account", "实际生效账号"), describeActualAccount(res.LiveMatchAlias, "", res.LiveFingerprint, res.Accounts))
	fmt.Fprintf(&b, "%s: %s\n", i18n.T("Last-recorded active alias", "上次记录的活动别名"), valueOrNone(recorded))
	if accountMismatch(res.LiveMatchAlias, res.LiveFingerprint, recorded) {
		b.WriteString(i18n.T(
			"Note: the actual live account differs from the last-recorded active alias; credentials may have changed outside agy-account.",
			"注意：实际生效账号与上次记录的活动别名不一致，凭据可能在 agy-account 之外被更改。",
		) + "\n")
	}
	if len(res.Warnings) > 0 {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Warnings", "警告"), strings.Join(res.Warnings, "; "))
	}
	if len(res.Accounts) > 0 {
		b.WriteString(i18n.T("Saved accounts:", "已保存账号：") + "\n")
		for _, acc := range res.Accounts {
			flags := make([]string, 0, 3)
			if acc.Active {
				flags = append(flags, i18n.T("recorded-active", "记录为活动"))
			}
			if acc.LiveMatch {
				flags = append(flags, i18n.T("live-match", "实际匹配"))
			}
			if acc.Disabled {
				flags = append(flags, i18n.T("disabled", "已禁用"))
			}
			line := "- " + acc.Alias
			if acc.Email != "" {
				line += " <" + acc.Email + ">"
			}
			if len(flags) > 0 {
				line += " [" + strings.Join(flags, ", ") + "]"
			}
			if acc.Priority != 0 {
				line += fmt.Sprintf(" priority=%d", acc.Priority)
			}
			if acc.Note != "" {
				line += " note=" + acc.Note
			}
			fallbackSummary := ""
			if acc.Quota != nil {
				fallbackSummary = acc.Quota.Summary
			}
			if display := quotaDisplay(acc.Quota, fallbackSummary, now); display != "" {
				line += "; " + i18n.T("quota", "额度") + ": " + display
			}
			b.WriteString(line + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func summarizeStatusResult(res *service.StatusResult) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	recorded := strings.TrimSpace(res.ActiveAlias)
	fmt.Fprintf(&b, "%s: %s\n", i18n.T("Actual live account", "实际生效账号"), describeActualAccount(res.LiveMatchAlias, res.LiveEmail, res.LiveFingerprint, nil))
	fmt.Fprintf(&b, "%s: %s\n", i18n.T("Last-recorded active alias", "上次记录的活动别名"), valueOrNone(recorded))
	if accountMismatch(res.LiveMatchAlias, res.LiveFingerprint, recorded) {
		b.WriteString(i18n.T(
			"Note: the actual live account differs from the last-recorded active alias; credentials may have changed outside agy-account.",
			"注意：实际生效账号与上次记录的活动别名不一致，凭据可能在 agy-account 之外被更改。",
		) + "\n")
	}
	if res.LiveEmail != "" {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Live email", "当前登录邮箱"), res.LiveEmail)
	}
	if res.KeyringBackend != "" {
		fmt.Fprintf(&b, "%s: %s (available=%t)\n", i18n.T("Keyring backend", "钥匙串后端"), res.KeyringBackend, res.KeyringAvailable)
	}
	if res.ServerStatus != nil {
		fmt.Fprintf(&b, "%s: running=%t\n", i18n.T("Shared agy server", "共享 agy server"), res.ServerStatus.Running)
	}
	if len(res.Warnings) > 0 {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Warnings", "警告"), strings.Join(res.Warnings, "; "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func summarizeQuotaUsage(owner string, quota *store.QuotaSnapshot, now time.Time) string {
	if quota == nil {
		return ""
	}
	display := quotaDisplay(quota, "", now)
	if display == "" {
		return ""
	}
	var b strings.Builder
	if strings.TrimSpace(owner) == "" {
		b.WriteString(i18n.T(
			"Quota fetched (no matching saved account to cache).",
			"已获取额度（未匹配到已保存账号，未缓存）。",
		) + "\n")
	} else {
		fmt.Fprintf(&b, "%s: %s\n", i18n.Tf("Quota cached for %q", "已为 %q 缓存额度", owner), display)
	}
	return strings.TrimRight(b.String(), "\n")
}

func summarizeNextResult(res *service.NextResult, quotas map[string]*store.QuotaSnapshot, now time.Time) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	if res.CurrentAlias != "" {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Current account", "当前账号"), res.CurrentAlias)
	}
	if res.Skipped {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Result", "结果"), i18n.T("skipped (preview/unchanged)", "已跳过（预览/无需切换）"))
		if res.Reason != "" {
			b.WriteString(res.Reason + "\n")
		}
	} else if res.Selected != nil {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Recommended next account", "推荐下一个账号"), res.Selected.Alias)
		if res.Reason != "" {
			fmt.Fprintf(&b, "%s: %s\n", i18n.T("Reason", "原因"), res.Reason)
		}
		if display := quotaDisplayForAlias(res.Selected.Alias, res.Selected.QuotaSummary, quotas, now); display != "" {
			fmt.Fprintf(&b, "%s: %s\n", i18n.T("Quota", "额度"), display)
		}
	} else if res.Reason != "" {
		b.WriteString(res.Reason + "\n")
	}
	if len(res.Candidates) > 0 {
		b.WriteString(i18n.T("Candidates:", "候选账号：") + "\n")
		for _, c := range res.Candidates {
			line := "- " + c.Alias
			if c.CurrentlyActive {
				line += " [" + i18n.T("current", "当前") + "]"
			}
			if c.Disabled {
				line += " [" + i18n.T("disabled", "已禁用") + "]"
			}
			if display := quotaDisplayForAlias(c.Alias, c.QuotaSummary, quotas, now); display != "" {
				line += "; " + i18n.T("quota", "额度") + ": " + display
			}
			b.WriteString(line + "\n")
		}
	}
	if res.Switch != nil {
		b.WriteString(i18n.T("Switch result:", "切换结果：") + "\n")
		b.WriteString(summarizeSwitchResult(res.Switch))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func summarizeSwitchResult(res *service.SwitchResult) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	alias := strings.TrimSpace(res.Alias)
	if alias != "" {
		if res.Email != "" {
			fmt.Fprintf(&b, "%s: %s (%s)\n", i18n.T("Target account", "目标账号"), alias, res.Email)
		} else {
			fmt.Fprintf(&b, "%s: %s\n", i18n.T("Target account", "目标账号"), alias)
		}
	}
	if res.BackfilledAlias != "" {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Backfilled refreshed tokens into", "已回写刷新令牌到"), res.BackfilledAlias)
	}
	if res.BackupPath != "" {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Backup", "备份"), res.BackupPath)
	}

	state := strings.TrimSpace(res.State)
	if res.Noop || state == "unchanged" {
		b.WriteString(i18n.T("Credentials: unchanged (not rewritten)", "凭据：未变更（未重写）") + "\n")
		b.WriteString(i18n.T("Server restart: not needed (credentials unchanged)", "后台服务重启：无需重启（凭据未变更）") + "\n")
	} else {
		b.WriteString(i18n.T("Credentials: written", "凭据：已写入") + "\n")
		switch state {
		case "restart_scheduled":
			line := i18n.T("Server restart: pending (background --wait scheduled)", "后台服务重启：等待中（已排期后台 --wait）")
			if res.ServerRestartPID != 0 {
				line += fmt.Sprintf(" (PID %d)", res.ServerRestartPID)
			}
			b.WriteString(line + "\n")
			b.WriteString(i18n.T("No retry needed now; the scheduled restart runs after the current turn. Verify later with account_status.", "当前无需重试；排期重启会在当前对话结束后执行，可稍后用 account_status 验证。") + "\n")
		case "restarted":
			b.WriteString(i18n.T("Server restart: verified (restarted)", "后台服务重启：已确认（已重启）") + "\n")
		case "reopen_required":
			b.WriteString(i18n.T("Server restart: not pending; reopen active agy sessions to use the new credentials", "后台服务重启：未排期；请重新打开活跃 agy 会话以使用新凭据") + "\n")
		case "unconfirmed":
			if res.ServerRestarted {
				b.WriteString(i18n.T("Server restarted, but account activation is unconfirmed.", "后台服务已重启，但账号生效状态尚未确认。") + "\n")
			} else {
				b.WriteString(i18n.T("Account activation is unconfirmed; review the warnings.", "账号生效状态尚未确认，请查看警告。") + "\n")
			}
		case "credentials_written":
			b.WriteString(i18n.T("Server restart: not scheduled (no shared server restart pending)", "后台服务重启：未排期（无共享服务重启待执行）") + "\n")
		default:
			switch {
			case res.ServerRestartScheduled:
				line := i18n.T("Server restart: pending (background --wait scheduled)", "后台服务重启：等待中（已排期后台 --wait）")
				if res.ServerRestartPID != 0 {
					line += fmt.Sprintf(" (PID %d)", res.ServerRestartPID)
				}
				b.WriteString(line + "\n")
			case res.ServerRestarted:
				b.WriteString(i18n.T("Server restart: verified (restarted)", "后台服务重启：已确认（已重启）") + "\n")
			case res.ServerRunning:
				b.WriteString(i18n.T("Server restart: unconfirmed; verify with `agy server status` or retry the switch", "后台服务重启：未确认；请用 `agy server status` 验证或重试切换") + "\n")
			default:
				b.WriteString(i18n.T("Server restart: not pending; reopen active agy sessions to use the new credentials", "后台服务重启：未排期；请重新打开活跃 agy 会话以使用新凭据") + "\n")
			}
		}
	}
	if res.Sync != nil && res.Sync.FileFallback {
		b.WriteString(i18n.T("No system keyring provider; using local credential files.", "系统钥匙串不可用，已使用本地凭据文件。") + "\n")
	}
	if res.Sync != nil && len(res.Sync.Warnings) > 0 {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Warnings", "警告"), strings.Join(res.Sync.Warnings, "; "))
	}
	if res.NextAction != "" {
		fmt.Fprintf(&b, "%s: %s\n", i18n.T("Next action", "下一步"), res.NextAction)
	}
	return strings.TrimRight(b.String(), "\n")
}

func quotaDisplay(q *store.QuotaSnapshot, fallbackSummary string, now time.Time) string {
	if q != nil {
		if display := strings.TrimSpace(service.QuotaDisplay(q, now)); display != "" {
			return display
		}
		if strings.TrimSpace(fallbackSummary) != "" {
			return strings.TrimSpace(fallbackSummary)
		}
		return strings.TrimSpace(q.Summary)
	}
	if strings.TrimSpace(fallbackSummary) != "" {
		return strings.TrimSpace(fallbackSummary)
	}
	return strings.TrimSpace(service.QuotaDisplay(nil, now))
}

func quotaDisplayForAlias(alias, fallbackSummary string, quotas map[string]*store.QuotaSnapshot, now time.Time) string {
	if quotas != nil {
		if q, ok := quotas[alias]; ok {
			return quotaDisplay(q, fallbackSummary, now)
		}
	}
	return strings.TrimSpace(fallbackSummary)
}

func describeActualAccount(liveMatchAlias, liveEmail, liveFingerprint string, accounts []service.AccountItem) string {
	match := strings.TrimSpace(liveMatchAlias)
	email := strings.TrimSpace(liveEmail)
	if match != "" && email == "" {
		for _, acc := range accounts {
			if acc.Alias == match {
				email = strings.TrimSpace(acc.Email)
				break
			}
		}
	}
	switch {
	case match != "" && email != "":
		return fmt.Sprintf("%s (%s)", match, email)
	case match != "":
		return match
	case email != "":
		return i18n.Tf("unmatched live login (%s)", "未匹配的当前登录（%s）", email)
	case strings.TrimSpace(liveFingerprint) != "":
		return i18n.Tf("unmatched live credentials (fingerprint %s)", "未匹配的实时凭据（指纹 %s）", shortFingerprint(liveFingerprint))
	default:
		return i18n.T("none (no live credentials detected)", "无（未检测到实时凭据）")
	}
}

func accountMismatch(liveMatchAlias, liveFingerprint, recorded string) bool {
	recorded = strings.TrimSpace(recorded)
	if recorded == "" {
		return false
	}
	match := strings.TrimSpace(liveMatchAlias)
	if match != "" {
		return match != recorded
	}
	return strings.TrimSpace(liveFingerprint) != ""
}

func shortFingerprint(fp string) string {
	fp = strings.TrimSpace(fp)
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}

func valueOrNone(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return i18n.T("none", "无")
	}
	return v
}

func jsonResult(v any) callToolResult {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errorResult(err)
	}
	return callToolResult{
		Content: []toolContent{{Type: "text", Text: string(data)}},
	}
}

func errorResult(err error) callToolResult {
	return callToolResult{
		Content: []toolContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}
