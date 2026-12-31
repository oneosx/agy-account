package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"agy-account/internal/i18n"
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
				"List all saved Antigravity CLI account profiles, active status, email, note, and live credential match.",
				"列出所有已保存的 Antigravity CLI 账号配置、当前激活状态、邮箱、备注及实时凭据匹配情况。",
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
				"Inspect current Antigravity login state, keyring backend availability, matched saved profile, and agy server status.",
				"检查当前 Antigravity 登录状态、系统钥匙串可用性、匹配的已保存账号及 agy server 运行状态。",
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
				"Switch live agy CLI credentials to a saved alias (automatically creates an encrypted backup first).",
				"将当前 agy CLI 凭据切换到指定已保存别名（切换前自动加密备份当前凭据）。",
			),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alias": map[string]any{
						"type":        "string",
						"description": i18n.T("Saved profile alias to activate.", "要激活的已保存账号别名。"),
					},
					"restart_server": map[string]any{
						"type": "boolean",
						"description": i18n.T(
							"Auto-schedule safe background `agy server restart --wait` when shared agy server is running (default: true). Pass false to skip.",
							"当共享 agy server 运行中时，切号后是否在后台自动排期安全的 `agy server restart --wait`（默认 true，传入 false 可跳过）。",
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
				"required":             []string{"alias"},
				"additionalProperties": false,
			},
		},
		{
			Name: "account_usage",
			Description: i18n.T(
				"Query current account quota usage via `agy usage --json` and cache the summary locally.",
				"通过 `agy usage --json` 查询当前账号配额使用情况并自动缓存摘要。",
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
						"description": i18n.T("Optional quota group filter: gemini or 3p/claude.", "可选配额分组过滤：gemini 或 3p/claude。"),
					},
					"min_quota": map[string]any{
						"type":        "integer",
						"description": i18n.T("Minimum remaining quota percentage threshold (0-100).", "最低剩余额度百分比阈值（0-100）。"),
					},
					"only_if_low": map[string]any{
						"type":        "boolean",
						"description": i18n.T("If true, skip switching when current account still meets min_quota.", "为 true 时，仅在当前账号低于 min_quota 阈值时才切换。"),
					},
					"apply": map[string]any{
						"type":        "boolean",
						"description": i18n.T("If true, immediately switch to the selected account; if false (default), preview only.", "为 true 时立即切换到推荐账号；为 false（默认）时仅预览推荐结果。"),
					},
					"restart_server": map[string]any{
						"type":        "boolean",
						"description": i18n.T("Auto-schedule safe background `agy server restart --wait` when apply is true and shared server is running (default: true).", "当 apply 为 true 且共享 agy server 运行中时，是否在后台自动排期 `agy server restart --wait`（默认 true）。"),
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
		return jsonResult(res)

	case "account_status":
		res, err := s.svc.Status(ctx)
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(res)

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
			RestartServer *bool  `json:"restart_server"`
			ForceRestart  bool   `json:"force_restart"`
			Strict        bool   `json:"strict"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errorResult(fmt.Errorf("invalid arguments: %w", err))
		}
		res, err := s.svc.Switch(ctx, args.Alias, buildMCPSwitchOptions(args.RestartServer, args.ForceRestart, args.Strict))
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(res)

	case "account_usage":
		out, _, _, err := s.svc.Usage(ctx, true)
		if err != nil {
			return errorResult(err)
		}
		return callToolResult{
			Content: []toolContent{{Type: "text", Text: out}},
		}

	case "account_next":
		var args struct {
			Group         string `json:"group"`
			MinQuota      int    `json:"min_quota"`
			OnlyIfLow     bool   `json:"only_if_low"`
			Apply         bool   `json:"apply"`
			RestartServer *bool  `json:"restart_server"`
			ForceRestart  bool   `json:"force_restart"`
			Strict        bool   `json:"strict"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return errorResult(fmt.Errorf("invalid arguments: %w", err))
			}
		}
		res, err := s.svc.SwitchNext(
			ctx,
			service.NextOptions{
				Group:     args.Group,
				MinQuota:  args.MinQuota,
				OnlyIfLow: args.OnlyIfLow,
			},
			buildMCPSwitchOptions(args.RestartServer, args.ForceRestart, args.Strict),
			!args.Apply,
		)
		if err != nil {
			return errorResult(err)
		}
		return jsonResult(res)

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
	if forceRestart {
		return service.SwitchOptions{
			RestartServer: true,
			ForceRestart:  true,
			Strict:        strict,
		}
	}
	if restartServer == nil || *restartServer {
		return service.SwitchOptions{
			DeferRestart: true,
			Strict:       strict,
		}
	}
	return service.SwitchOptions{Strict: strict}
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
