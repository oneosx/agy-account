package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"agy-account/internal/agy"
	"agy-account/internal/handoff"
	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

// serverController abstracts agy server & usage operations for testability.
type serverController interface {
	Usage(ctx context.Context, asJSON bool) (string, error)
	ServerStatus(ctx context.Context) (*agy.ServerStatusResult, error)
	ServerRestart(ctx context.Context, force bool) (string, error)
	ServerRestartWait(ctx context.Context) (string, error)
	StartDetachedServerRestartWait() (int, error)
}

// Service orchestrates account storage, OS credential sync, and agy CLI calls.
type Service struct {
	Store           *store.Store
	Keyring         *keyring.Manager
	Agy             *agy.Client
	serverCtl       serverController
	processDetector func(context.Context) ActiveProcessInfo
}

func (s *Service) agyController() serverController {
	if s != nil && s.serverCtl != nil {
		return s.serverCtl
	}
	if s != nil && s.Agy != nil {
		return s.Agy
	}
	return nil
}

func (s *Service) detectActiveProcesses(ctx context.Context) ActiveProcessInfo {
	if s != nil && s.processDetector != nil {
		return s.processDetector(ctx)
	}
	return DetectActiveAgyProcesses(ctx)
}

// AccountItem enriches store.AccountMeta with live-session status flags.
type AccountItem struct {
	store.AccountMeta
	Active    bool `json:"active"`
	LiveMatch bool `json:"live_match"`
}

// ListResult represents the account inventory and current live state.
type ListResult struct {
	ActiveAlias     string        `json:"active_alias"`
	LiveMatchAlias  string        `json:"live_match_alias,omitempty"`
	LiveFingerprint string        `json:"live_fingerprint,omitempty"`
	Accounts        []AccountItem `json:"accounts"`
	Warnings        []string      `json:"warnings"`
}

// StatusResult summarizes live authentication, keyring, store, and server state.
type StatusResult struct {
	OS                 string                  `json:"os"`
	Arch               string                  `json:"arch"`
	AgyVersion         string                  `json:"agy_version,omitempty"`
	StoreDir           string                  `json:"store_dir"`
	UnifiedSessionFile string                  `json:"unified_session_file"`
	UnifiedTokenFile   string                  `json:"unified_token_file"`
	TokenFile          string                  `json:"token_file"`
	KeyringBackend     string                  `json:"keyring_backend"`
	KeyringAvailable   bool                    `json:"keyring_available"`
	ActiveAlias        string                  `json:"active_alias,omitempty"`
	LiveMatchAlias     string                  `json:"live_match_alias,omitempty"`
	LiveFingerprint    string                  `json:"live_fingerprint,omitempty"`
	LiveEmail          string                  `json:"live_email,omitempty"`
	SavedCount         int                     `json:"saved_count"`
	KeyStorage         string                  `json:"key_storage,omitempty"`
	LoginStatus        *agy.LoginStatusResult  `json:"login_status,omitempty"`
	ServerStatus       *agy.ServerStatusResult `json:"server_status,omitempty"`
	Warnings           []string                `json:"warnings"`
}

// SwitchOptions configures account switching behavior.
type SwitchOptions struct {
	RestartServer bool
	ForceRestart  bool
	WaitRestart   bool
	DeferRestart  bool
	Strict        bool
}

// SwitchResult reports what changed during an account switch.
type SwitchResult struct {
	Alias                  string              `json:"alias"`
	Email                  string              `json:"email,omitempty"`
	BackfilledAlias        string              `json:"backfilled_alias,omitempty"`
	BackupPath             string              `json:"backup_path,omitempty"`
	RolledBack             bool                `json:"rolled_back,omitempty"`
	ActiveAgyPIDs          []int               `json:"active_agy_pids,omitempty"`
	Sync                   *keyring.SyncReport `json:"sync"`
	ServerRunning          bool                `json:"server_running"`
	ServerRestarted        bool                `json:"server_restarted"`
	ServerRestartScheduled bool                `json:"server_restart_scheduled,omitempty"`
	ServerRestartPID       int                 `json:"server_restart_pid,omitempty"`
	RestartOutput          string              `json:"restart_output,omitempty"`
	NextAction             string              `json:"next_action"`
}

// UsageAllItem describes one account's quota refresh outcome during `usage --all`.
type UsageAllItem struct {
	Alias   string               `json:"alias"`
	Email   string               `json:"email,omitempty"`
	Summary string               `json:"summary,omitempty"`
	Quota   *store.QuotaSnapshot `json:"quota,omitempty"`
	Error   string               `json:"error,omitempty"`
}

// UsageAllResult summarizes batch quota refresh results across saved accounts.
type UsageAllResult struct {
	RestoredAlias string         `json:"restored_alias,omitempty"`
	BackupPath    string         `json:"backup_path,omitempty"`
	Total         int            `json:"total"`
	Succeeded     int            `json:"succeeded"`
	Failed        int            `json:"failed"`
	Accounts      []UsageAllItem `json:"accounts"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// NextOptions configures selecting the next recommended account.
type NextOptions struct {
	Group     string // "", "gemini", "3p"/"claude"
	MinQuota  int    // minimum remaining percentage (0..100); below this counts as low/unavailable
	OnlyIfLow bool   // if true, skip switching when current account still meets MinQuota
}

// NextCandidate describes an evaluated account candidate for smart rotation.
type NextCandidate struct {
	Alias            string    `json:"alias"`
	Email            string    `json:"email,omitempty"`
	Priority         int       `json:"priority,omitempty"`
	Disabled         bool      `json:"disabled,omitempty"`
	Score            float64   `json:"score"`
	QuotaKnown       bool      `json:"quota_known"`
	Exhausted        bool      `json:"exhausted"`
	BelowThreshold   bool      `json:"below_threshold,omitempty"`
	QuotaSummary     string    `json:"quota_summary,omitempty"`
	NextReset        time.Time `json:"next_reset,omitempty"`
	LastUsedAt       time.Time `json:"last_used_at,omitempty"`
	CurrentlyActive  bool      `json:"currently_active,omitempty"`
	SelectionComment string    `json:"selection_comment,omitempty"`
}

// NextResult describes the selected next account and all evaluated candidates.
type NextResult struct {
	CurrentAlias string          `json:"current_alias,omitempty"`
	Group        string          `json:"group,omitempty"`
	MinQuota     int             `json:"min_quota,omitempty"`
	Skipped      bool            `json:"skipped,omitempty"`
	Selected     *NextCandidate  `json:"selected,omitempty"`
	Candidates   []NextCandidate `json:"candidates"`
	Reason       string          `json:"reason"`
	Switch       *SwitchResult   `json:"switch,omitempty"`
}

// RestoreBackupResult reports what happened during backup restoration.
type RestoreBackupResult struct {
	Backup                 store.BackupInfo    `json:"backup"`
	SavedAlias             string              `json:"saved_alias,omitempty"`
	BackupPath             string              `json:"safety_backup_path,omitempty"`
	Sync                   *keyring.SyncReport `json:"sync"`
	ServerRunning          bool                `json:"server_running"`
	ServerRestarted        bool                `json:"server_restarted"`
	ServerRestartScheduled bool                `json:"server_restart_scheduled,omitempty"`
	ServerRestartPID       int                 `json:"server_restart_pid,omitempty"`
	NextAction             string              `json:"next_action"`
}

// HandoffOptions configures generating a local coding-progress handoff summary.
type HandoffOptions struct {
	ConversationID string
	TargetAlias    string
	OutputPath     string
	MaxMessages    int
}

// ContinueOptions configures one-command account switching and session continuation.
type ContinueOptions struct {
	ConversationID string
	Model          string
	UseHandoff     bool
	HandoffOut     string
	MaxMessages    int
	NoRestart      bool
	ForceRestart   bool
	DryRun         bool
}

// ContinueResult describes the switch and launch plan/result for `continue`.
type ContinueResult struct {
	Alias       string          `json:"alias"`
	DryRun      bool            `json:"dry_run"`
	Switch      *SwitchResult   `json:"switch,omitempty"`
	Handoff     *handoff.Result `json:"handoff,omitempty"`
	LaunchCmd   string          `json:"launch_cmd"`
	LaunchArgs  []string        `json:"launch_args"`
}

// New constructs a default Service wired to the host OS keyring, local store, and agy CLI.
func New() (*Service, error) {
	st, err := store.Open("")
	if err != nil {
		return nil, err
	}
	km, err := keyring.NewManager()
	if err != nil {
		return nil, err
	}
	if km != nil && km.Backend != nil && km.Backend.Available() {
		st.KeyProvider = store.NewKeyringKeyProvider(st.BaseDir, km.Backend)
	}
	return &Service{
		Store:   st,
		Keyring: km,
		Agy:     agy.NewClient(""),
	}, nil
}

// SaveCurrent snapshots the currently active agy credential under alias.
func (s *Service) SaveCurrent(ctx context.Context, alias, email, note string) (*store.AccountMeta, []string, error) {
	live, warnings, err := s.Keyring.ReadLive(ctx)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, warnings, errors.New(i18n.T(
				"no live agy credentials found; sign in with `agy login` first",
				"未检测到当前已登录的 agy 凭据，请先执行 `agy login` 登录",
			))
		}
		return nil, warnings, err
	}

	resolvedEmail := strings.TrimSpace(email)
	if resolvedEmail == "" && s.Agy != nil {
		if status, statusErr := s.Agy.LoginStatus(ctx); statusErr == nil && status.SignedIn {
			resolvedEmail = extractEmailFromStatus(status.Output)
		}
	}

	meta, err := s.Store.Save(alias, resolvedEmail, note, live)
	if err != nil {
		return nil, warnings, err
	}
	return meta, warnings, nil
}

// LoginAndSave backs up any live credential, signs out, runs `agy login`, and saves the new credential.
func (s *Service) LoginAndSave(
	ctx context.Context,
	alias string,
	email string,
	note string,
	noBrowser bool,
) (*store.AccountMeta, string, error) {
	if err := store.ValidateAlias(alias); err != nil {
		return nil, "", err
	}

	var backupPath string
	if live, _, err := s.Keyring.ReadLive(ctx); err == nil {
		_, _ = s.tryBackfillLive(ctx, live, alias)
		backupPath, err = s.Store.BackupLive("before-login-"+alias, live)
		if err != nil {
			return nil, "", err
		}
	}

	// Best-effort sign-out before interactive login so agy starts a fresh OAuth flow.
	_, _ = s.Agy.Logout(ctx)
	_, _ = s.Keyring.ClearLive(ctx)

	if err := s.Agy.Login(ctx, noBrowser); err != nil {
		return nil, backupPath, err
	}

	meta, _, err := s.SaveCurrent(ctx, alias, email, note)
	if err != nil {
		return nil, backupPath, fmt.Errorf("login succeeded but saving snapshot failed: %w", err)
	}
	return meta, backupPath, nil
}

// List returns all saved accounts enriched with live credential matching.
func (s *Service) List(ctx context.Context) (*ListResult, error) {
	accounts, activeAlias, err := s.Store.List()
	if err != nil {
		return nil, err
	}

	res := &ListResult{
		ActiveAlias: activeAlias,
		Accounts:    make([]AccountItem, 0, len(accounts)),
		Warnings:    []string{},
	}

	if live, warnings, err := s.Keyring.ReadLive(ctx); err == nil {
		res.Warnings = append(res.Warnings, warnings...)
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		res.LiveFingerprint = meta.Fingerprint
		if matched, findErr := s.Store.FindByFingerprint(meta.Fingerprint); findErr == nil {
			res.LiveMatchAlias = matched
		}
	} else {
		res.Warnings = append(res.Warnings, warnings...)
	}

	for _, acc := range accounts {
		res.Accounts = append(res.Accounts, AccountItem{
			AccountMeta: acc,
			Active:      acc.Alias == activeAlias,
			LiveMatch:   res.LiveFingerprint != "" && acc.Fingerprint == res.LiveFingerprint,
		})
	}

	return res, nil
}

// Status collects diagnostics across local store, live credentials, and agy CLI.
func (s *Service) Status(ctx context.Context) (*StatusResult, error) {
	accounts, activeAlias, err := s.Store.List()
	if err != nil {
		return nil, err
	}

	res := &StatusResult{
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		StoreDir:           s.Store.BaseDir,
		UnifiedSessionFile: s.Keyring.UnifiedSessionFile,
		UnifiedTokenFile:   s.Keyring.UnifiedTokenFile,
		TokenFile:          s.Keyring.TokenFile,
		ActiveAlias:        activeAlias,
		SavedCount:         len(accounts),
		Warnings:           []string{},
	}

	if s.Keyring.Backend != nil {
		res.KeyringBackend = s.Keyring.Backend.Name()
		res.KeyringAvailable = s.Keyring.Backend.Available()
	}
	if ks, ksErr := s.Store.KeyStorageStatus(ctx); ksErr == nil && ks != nil {
		if ks.BackendName != "" && ks.Mode == "os-keyring" {
			res.KeyStorage = ks.Mode + " (" + ks.BackendName + ")"
		} else {
			res.KeyStorage = ks.Mode
		}
	} else if ksErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("key storage status: %v", ksErr))
	}

	if live, warnings, err := s.Keyring.ReadLive(ctx); err == nil {
		res.Warnings = append(res.Warnings, warnings...)
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		res.LiveFingerprint = meta.Fingerprint
		res.LiveEmail = meta.Email
		if matched, findErr := s.Store.FindByFingerprint(meta.Fingerprint); findErr == nil {
			res.LiveMatchAlias = matched
		}
	} else {
		res.Warnings = append(res.Warnings, warnings...)
	}

	if s.Agy != nil {
		if ver, err := s.Agy.Version(ctx); err == nil && ver != "" {
			res.AgyVersion = ver
		}
		if loginStatus, err := s.Agy.LoginStatus(ctx); err == nil {
			res.LoginStatus = loginStatus
			if res.LiveEmail == "" && loginStatus.SignedIn {
				res.LiveEmail = extractEmailFromStatus(loginStatus.Output)
			}
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("agy login --status: %v", err))
		}
		if serverStatus, err := s.Agy.ServerStatus(ctx); err == nil {
			res.ServerStatus = serverStatus
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("agy server status: %v", err))
		}
	}

	return res, nil
}

// Switch activates a saved account profile after creating an encrypted backup of the current live session
// and auto-backfilling refreshed OAuth tokens into the previous account's snapshot when unambiguously matched.
func (s *Service) Switch(ctx context.Context, alias string, opts SwitchOptions) (*SwitchResult, error) {
	procInfo := s.detectActiveProcesses(ctx)
	if opts.Strict && procInfo.Count > 0 {
		return nil, errors.New(i18n.Tf(
			"strict mode aborted switch: %d active agy process(es) detected (PIDs: %v); exit them first or omit --strict",
			"严格模式已中止切号：检测到 %d 个活跃 agy 进程（PID: %v），请先退出后再切换（或去掉 --strict）",
			procInfo.Count,
			procInfo.PIDs,
		))
	}

	snap, err := s.Store.GetSnapshot(alias)
	if err != nil {
		return nil, err
	}

	var prevLive *keyring.LiveCredential
	var backupPath string
	var backfilledAlias string
	if live, _, err := s.Keyring.ReadLive(ctx); err == nil {
		prevLive = live
		if bf, bfErr := s.tryBackfillLive(ctx, live, alias); bfErr == nil {
			backfilledAlias = bf
		}
		backupPath, err = s.Store.BackupLive("before-switch-"+alias, live)
		if err != nil {
			return nil, err
		}
	}

	syncReport, err := s.Keyring.WriteLive(ctx, &keyring.LiveCredential{
		UnifiedSession:       snap.UnifiedSession,
		UnifiedSessionMarker: snap.UnifiedSessionMarker,
		UnifiedKeyring:       snap.UnifiedKeyring,
		UnifiedToken:         snap.UnifiedToken,
		KeyringSecret:        snap.KeyringSecret,
		FileMirror:           snap.FileMirror,
	})
	if err != nil {
		if prevLive != nil {
			if _, rbErr := s.Keyring.WriteLive(ctx, prevLive); rbErr == nil {
				return nil, fmt.Errorf("%w (rolled back to previous live credentials)", err)
			} else {
				return nil, fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
			}
		}
		return nil, err
	}

	if err := s.Store.SetActive(alias); err != nil {
		if prevLive != nil {
			_, _ = s.Keyring.WriteLive(ctx, prevLive)
		}
		return nil, err
	}

	res := &SwitchResult{
		Alias:           alias,
		Email:           snap.Email,
		BackfilledAlias: backfilledAlias,
		BackupPath:      backupPath,
		Sync:            syncReport,
		NextAction: i18n.T(
			"Restart active agy CLI sessions (and run `agy server restart` if using the shared server) for the switched account to take effect.",
			"请重启当前活跃的 agy CLI 会话（如使用共享后台服务请执行 `agy server restart`），切换后的账号即可生效。",
		),
	}

	if procInfo.Count > 0 {
		res.ActiveAgyPIDs = procInfo.PIDs
		res.Sync.Warnings = append(res.Sync.Warnings, i18n.Tf(
			"%d active agy process(es) detected (PIDs: %v); exit and reopen them so they do not overwrite refreshed tokens",
			"检测到 %d 个活跃 agy 进程（PID: %v），请及时退出重开以避免旧会话并发回写凭据",
			procInfo.Count,
			procInfo.PIDs,
		))
		if len(procInfo.CustomDirPIDs) > 0 {
			res.Sync.Warnings = append(res.Sync.Warnings, i18n.Tf(
				"agy process(es) with --gemini-dir/--app-data-dir detected (PIDs: %v); they still share the global keyring slot (service=gemini) and may overwrite switched tokens",
				"检测到带 --gemini-dir/--app-data-dir 参数的 agy 进程（PID: %v），它们仍共用全局钥匙串槽位（service=gemini），可能覆盖刚切换的令牌",
				procInfo.CustomDirPIDs,
			))
		}
	}

	restartOutcome := s.applyServerRestart(ctx, opts, &res.Sync.Warnings)
	res.ServerRunning = restartOutcome.Running
	res.ServerRestarted = restartOutcome.Restarted
	res.ServerRestartScheduled = restartOutcome.Scheduled
	res.ServerRestartPID = restartOutcome.ScheduledPID
	res.RestartOutput = restartOutcome.Output
	if restartOutcome.NextAction != "" {
		res.NextAction = restartOutcome.NextAction
	}

	return res, nil
}

// Handoff writes a markdown summary of workspace git changes and recent conversation messages.
func (s *Service) Handoff(ctx context.Context, opts HandoffOptions) (*handoff.Result, error) {
	outPath := strings.TrimSpace(opts.OutputPath)
	if outPath == "" {
		stamp := time.Now().UTC().Format("20060102T150405Z")
		suffix := "session"
		if strings.TrimSpace(opts.TargetAlias) != "" {
			suffix = strings.TrimSpace(opts.TargetAlias)
		}
		outPath = filepath.Join(s.Store.BaseDir, "handoffs", fmt.Sprintf("%s-%s.md", stamp, suffix))
	}

	return handoff.Generate(ctx, handoff.Options{
		ConversationID: opts.ConversationID,
		TargetAlias:    opts.TargetAlias,
		OutputPath:     outPath,
		MaxMessages:    opts.MaxMessages,
	})
}

// Continue switches to alias, restarts agy server (unless NoRestart), and launches agy
// resuming either the latest/specified conversation or a fresh session with a handoff file.
func (s *Service) Continue(ctx context.Context, alias string, opts ContinueOptions) (*ContinueResult, error) {
	if _, err := s.Store.GetSnapshot(alias); err != nil {
		return nil, err
	}

	launchOpts := agy.LaunchOptions{
		Continue:       !opts.UseHandoff && strings.TrimSpace(opts.ConversationID) == "",
		ConversationID: opts.ConversationID,
		Model:          opts.Model,
	}

	if opts.DryRun {
		if opts.UseHandoff {
			previewPath := opts.HandoffOut
			if strings.TrimSpace(previewPath) == "" {
				previewPath = filepath.Join(s.Store.BaseDir, "handoffs", "<timestamp>-"+alias+".md")
			}
			launchOpts.PromptInteractive = buildHandoffPrompt(previewPath)
		}
		args := agy.BuildLaunchArgs(launchOpts)
		bin := "agy"
		if s.Agy != nil && s.Agy.Binary != "" {
			bin = s.Agy.Binary
		}
		return &ContinueResult{
			Alias:      alias,
			DryRun:     true,
			LaunchCmd:  bin + " " + strings.Join(args, " "),
			LaunchArgs: args,
		}, nil
	}

	var handoffRes *handoff.Result
	if opts.UseHandoff {
		var err error
		handoffRes, err = s.Handoff(ctx, HandoffOptions{
			ConversationID: opts.ConversationID,
			TargetAlias:    alias,
			OutputPath:     opts.HandoffOut,
			MaxMessages:    opts.MaxMessages,
		})
		if err != nil {
			return nil, fmt.Errorf("generating handoff summary: %w", err)
		}
		launchOpts.PromptInteractive = buildHandoffPrompt(handoffRes.OutputPath)
	}

	switchRes, err := s.Switch(ctx, alias, SwitchOptions{
		RestartServer: !opts.NoRestart,
		ForceRestart:  opts.ForceRestart,
	})
	if err != nil {
		return nil, err
	}

	args := agy.BuildLaunchArgs(launchOpts)
	bin := "agy"
	if s.Agy != nil && s.Agy.Binary != "" {
		bin = s.Agy.Binary
	}

	res := &ContinueResult{
		Alias:      alias,
		Switch:     switchRes,
		Handoff:    handoffRes,
		LaunchCmd:  bin + " " + strings.Join(args, " "),
		LaunchArgs: args,
	}

	if s.Agy != nil {
		if err := s.Agy.Launch(ctx, launchOpts); err != nil {
			return res, err
		}
	}

	return res, nil
}

// Usage queries `agy usage` and best-effort caches the parsed quota summary on the active/matched account.
func (s *Service) Usage(ctx context.Context, asJSON bool) (string, *store.QuotaSnapshot, string, error) {
	ctl := s.agyController()
	if ctl == nil {
		return "", nil, "", errors.New("agy CLI client is not configured")
	}
	out, err := ctl.Usage(ctx, asJSON)
	if err != nil {
		return "", nil, "", err
	}

	quota, parseErr := ParseQuotaOutput(out, time.Now().UTC())
	if parseErr != nil || quota == nil {
		return out, nil, "", nil
	}

	owner := s.resolveCurrentOwnerAlias(ctx)
	if owner != "" {
		_ = s.Store.UpdateQuota(owner, quota)
	}
	return out, quota, owner, nil
}

// UsageAll sequentially switches through all enabled saved accounts to refresh and cache
// each account's quota via `agy usage --json`, then restores the original live credentials.
func (s *Service) UsageAll(ctx context.Context, force bool) (*UsageAllResult, error) {
	ctl := s.agyController()
	if ctl == nil {
		return nil, errors.New("agy CLI client is not configured")
	}

	procInfo := s.detectActiveProcesses(ctx)
	if procInfo.Count > 0 && !force {
		return nil, errors.New(i18n.Tf(
			"%d active agy process(es) detected (PIDs: %v); exit them before running `usage --all` so credentials are not overwritten (or pass --force)",
			"检测到 %d 个活跃 agy 进程（PID: %v）；运行 `usage --all` 需临时轮换凭据，请先退出活跃会话（或附加 --force）",
			procInfo.Count,
			procInfo.PIDs,
		))
	}

	accounts, origActive, err := s.Store.List()
	if err != nil {
		return nil, err
	}
	enabled := make([]store.AccountMeta, 0, len(accounts))
	for _, acc := range accounts {
		if !acc.Disabled {
			enabled = append(enabled, acc)
		}
	}
	if len(enabled) == 0 {
		return nil, errors.New(i18n.T(
			"no enabled saved accounts found; save an account first with `agy-account save <alias>`",
			"暂无已启用的保存账号，请先使用 `agy-account save <别名>` 保存账号",
		))
	}

	var origLive *keyring.LiveCredential
	var backupPath string
	var restoredAlias string
	if live, _, liveErr := s.Keyring.ReadLive(ctx); liveErr == nil {
		origLive = live
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		if matched, _ := s.Store.FindByFingerprint(meta.Fingerprint); matched != "" {
			restoredAlias = matched
			_, _ = s.tryBackfillLive(ctx, live, "")
		} else {
			restoredAlias = origActive
		}
		backupPath, err = s.Store.BackupLive("before-usage-all", live)
		if err != nil {
			return nil, err
		}
	}

	res := &UsageAllResult{
		RestoredAlias: restoredAlias,
		BackupPath:    backupPath,
		Total:         len(enabled),
		Accounts:      make([]UsageAllItem, 0, len(enabled)),
	}

	defer func() {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if origLive != nil {
			if _, wErr := s.Keyring.WriteLive(restoreCtx, origLive); wErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("restoring original credentials failed: %v", wErr))
			}
		} else {
			_, _ = s.Keyring.ClearLive(restoreCtx)
		}
		if origActive != "" {
			_ = s.Store.SetActive(origActive)
		}
	}()

	now := time.Now().UTC()
	for _, acc := range enabled {
		if ctx.Err() != nil {
			res.Accounts = append(res.Accounts, UsageAllItem{
				Alias: acc.Alias,
				Email: acc.Email,
				Error: ctx.Err().Error(),
			})
			res.Failed++
			continue
		}

		snap, snapErr := s.Store.GetSnapshot(acc.Alias)
		if snapErr != nil {
			res.Accounts = append(res.Accounts, UsageAllItem{
				Alias: acc.Alias,
				Email: acc.Email,
				Error: snapErr.Error(),
			})
			res.Failed++
			continue
		}

		if _, wErr := s.Keyring.WriteLive(ctx, &keyring.LiveCredential{
			UnifiedSession:       snap.UnifiedSession,
			UnifiedSessionMarker: snap.UnifiedSessionMarker,
			UnifiedKeyring:       snap.UnifiedKeyring,
			UnifiedToken:         snap.UnifiedToken,
			KeyringSecret:        snap.KeyringSecret,
			FileMirror:           snap.FileMirror,
		}); wErr != nil {
			res.Accounts = append(res.Accounts, UsageAllItem{
				Alias: acc.Alias,
				Email: acc.Email,
				Error: wErr.Error(),
			})
			res.Failed++
			continue
		}

		out, uErr := ctl.Usage(ctx, true)
		if uErr != nil {
			res.Accounts = append(res.Accounts, UsageAllItem{
				Alias: acc.Alias,
				Email: acc.Email,
				Error: uErr.Error(),
			})
			res.Failed++
			continue
		}

		quota, pErr := ParseQuotaOutput(out, now)
		if pErr != nil || quota == nil {
			msg := "could not parse quota output"
			if pErr != nil {
				msg = pErr.Error()
			}
			res.Accounts = append(res.Accounts, UsageAllItem{
				Alias: acc.Alias,
				Email: acc.Email,
				Error: msg,
			})
			res.Failed++
			continue
		}

		if uqErr := s.Store.UpdateQuota(acc.Alias, quota); uqErr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("updating quota cache for %q: %v", acc.Alias, uqErr))
		}
		res.Accounts = append(res.Accounts, UsageAllItem{
			Alias:   acc.Alias,
			Email:   acc.Email,
			Summary: quota.Summary,
			Quota:   quota,
		})
		res.Succeeded++
	}

	return res, nil
}

// SelectNext picks the best next enabled saved account based on priority, cached quota threshold, and LRU rotation.
func (s *Service) SelectNext(ctx context.Context, opts NextOptions) (*NextResult, error) {
	accounts, activeAlias, err := s.Store.List()
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, errors.New(i18n.T(
			"no saved accounts available",
			"暂无已保存账号",
		))
	}

	minQuota := opts.MinQuota
	if minQuota < 0 {
		minQuota = 0
	}
	if minQuota > 100 {
		minQuota = 100
	}
	thresholdFrac := float64(minQuota) / 100.0
	if minQuota == 0 {
		thresholdFrac = 0.001
	}

	current := activeAlias
	if live, _, liveErr := s.Keyring.ReadLive(ctx); liveErr == nil {
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		if matched, _ := s.Store.FindByFingerprint(meta.Fingerprint); matched != "" {
			current = matched
		}
	}

	now := time.Now().UTC()
	candidates := make([]NextCandidate, 0, len(accounts))
	var currentCand *NextCandidate
	enabledCount := 0
	for _, acc := range accounts {
		score, known, exhausted, nextReset := EffectiveQuotaScore(acc.Quota, opts.Group, now)
		belowThreshold := exhausted || (known && score+0.0001 < thresholdFrac)
		if !known {
			score = 0.5 // neutral score for unchecked accounts: above exhausted, below >50% known
		}
		summary := ""
		if acc.Quota != nil {
			summary = FormatQuotaSummary(acc.Quota, now)
		}
		c := NextCandidate{
			Alias:           acc.Alias,
			Email:           acc.Email,
			Priority:        acc.Priority,
			Disabled:        acc.Disabled,
			Score:           score,
			QuotaKnown:      known,
			Exhausted:       exhausted,
			BelowThreshold:  belowThreshold,
			QuotaSummary:    summary,
			NextReset:       nextReset,
			LastUsedAt:      acc.LastUsedAt,
			CurrentlyActive: acc.Alias == current,
		}
		if !acc.Disabled {
			enabledCount++
		}
		candidates = append(candidates, c)
		if c.CurrentlyActive {
			copyC := c
			currentCand = &copyC
		}
	}

	if enabledCount == 0 {
		return nil, errors.New(i18n.T(
			"all saved accounts are disabled; enable one with `agy-account enable <alias>`",
			"所有已保存账号均已禁用，请先使用 `agy-account enable <别名>` 启用",
		))
	}

	// If --if-low is set and current enabled account still meets the minimum quota threshold, keep it.
	if opts.OnlyIfLow && currentCand != nil && !currentCand.Disabled && currentCand.QuotaKnown && !currentCand.BelowThreshold {
		reason := i18n.Tf(
			"current account %q still has %d%% remaining (>= %d%% threshold); switch skipped",
			"当前账号 %q 剩余额度 %d%%（达到 %d%% 阈值），无需切换",
			currentCand.Alias,
			int(math.Round(currentCand.Score*100)),
			minQuota,
		)
		return &NextResult{
			CurrentAlias: current,
			Group:        strings.TrimSpace(opts.Group),
			MinQuota:     minQuota,
			Skipped:      true,
			Selected:     currentCand,
			Candidates:   candidates,
			Reason:       reason,
		}, nil
	}

	eligible := make([]NextCandidate, 0, enabledCount)
	for _, c := range candidates {
		if c.Disabled {
			continue
		}
		if enabledCount > 1 && c.CurrentlyActive {
			continue
		}
		eligible = append(eligible, c)
	}

	slices.SortFunc(eligible, func(a, b NextCandidate) int {
		if a.BelowThreshold != b.BelowThreshold {
			if !a.BelowThreshold {
				return -1
			}
			return 1
		}
		if a.Exhausted != b.Exhausted {
			if !a.Exhausted {
				return -1
			}
			return 1
		}
		if a.Exhausted && b.Exhausted {
			// Both exhausted: prefer the one that resets soonest.
			if !a.NextReset.Equal(b.NextReset) {
				if a.NextReset.IsZero() {
					return 1
				}
				if b.NextReset.IsZero() {
					return -1
				}
				if a.NextReset.Before(b.NextReset) {
					return -1
				}
				return 1
			}
		}
		if a.Priority != b.Priority {
			if a.Priority > b.Priority {
				return -1
			}
			return 1
		}
		if math.Abs(a.Score-b.Score) > 0.001 {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		// Tie-breaker: least recently used first (round-robin).
		if !a.LastUsedAt.Equal(b.LastUsedAt) {
			if a.LastUsedAt.Before(b.LastUsedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Alias, b.Alias)
	})

	selected := eligible[0]
	reason := describeSelectionReason(selected, enabledCount, minQuota)
	selected.SelectionComment = reason

	return &NextResult{
		CurrentAlias: current,
		Group:        strings.TrimSpace(opts.Group),
		MinQuota:     minQuota,
		Selected:     &selected,
		Candidates:   candidates,
		Reason:       reason,
	}, nil
}

// SwitchNext selects the next recommended account and switches to it unless dryRun or skipped.
func (s *Service) SwitchNext(ctx context.Context, nextOpts NextOptions, switchOpts SwitchOptions, dryRun bool) (*NextResult, error) {
	plan, err := s.SelectNext(ctx, nextOpts)
	if err != nil {
		return nil, err
	}
	if dryRun || plan.Skipped || plan.Selected == nil {
		return plan, nil
	}
	sw, err := s.Switch(ctx, plan.Selected.Alias, switchOpts)
	if err != nil {
		return plan, err
	}
	plan.Switch = sw
	return plan, nil
}

// EditAccount updates non-secret metadata on a saved account.
func (s *Service) EditAccount(alias string, patch store.MetaPatch) (*store.AccountMeta, error) {
	return s.Store.UpdateMeta(alias, patch)
}

// SetDisabled enables or disables an account for smart rotation.
func (s *Service) SetDisabled(alias string, disabled bool) (*store.AccountMeta, error) {
	return s.Store.SetDisabled(alias, disabled)
}

// ListBackups returns encrypted safety backups sorted newest first.
func (s *Service) ListBackups() ([]store.BackupInfo, error) {
	return s.Store.ListBackups()
}

// RestoreBackup restores a saved backup file into live credentials (creating a safety backup first).
func (s *Service) RestoreBackup(ctx context.Context, target, saveAsAlias string, opts SwitchOptions) (*RestoreBackupResult, error) {
	snap, info, err := s.Store.GetBackupSnapshot(target)
	if err != nil {
		return nil, err
	}

	var prevLive *keyring.LiveCredential
	var safetyBackup string
	if live, _, err := s.Keyring.ReadLive(ctx); err == nil {
		prevLive = live
		safetyBackup, err = s.Store.BackupLive("before-restore", live)
		if err != nil {
			return nil, err
		}
	}

	cred := &keyring.LiveCredential{
		UnifiedSession:       snap.UnifiedSession,
		UnifiedSessionMarker: snap.UnifiedSessionMarker,
		UnifiedKeyring:       snap.UnifiedKeyring,
		UnifiedToken:         snap.UnifiedToken,
		KeyringSecret:        snap.KeyringSecret,
		FileMirror:           snap.FileMirror,
	}
	syncReport, err := s.Keyring.WriteLive(ctx, cred)
	if err != nil {
		if prevLive != nil {
			_, _ = s.Keyring.WriteLive(ctx, prevLive)
		}
		return nil, err
	}

	savedAlias := strings.TrimSpace(saveAsAlias)
	if savedAlias != "" {
		if _, err := s.Store.Save(savedAlias, snap.Email, "restored from "+info.Name, cred); err != nil {
			return nil, err
		}
	}

	nextAction := i18n.T(
		"Restart active agy CLI sessions (and run `agy server restart` if using the shared server) for the restored credentials to take effect.",
		"请重启当前活跃的 agy CLI 会话（如使用共享后台服务请执行 `agy server restart`），恢复后的凭据即可生效。",
	)
	restartOutcome := s.applyServerRestart(ctx, opts, &syncReport.Warnings)
	if restartOutcome.NextAction != "" {
		nextAction = restartOutcome.NextAction
	}

	return &RestoreBackupResult{
		Backup:                 info,
		SavedAlias:             savedAlias,
		BackupPath:             safetyBackup,
		Sync:                   syncReport,
		ServerRunning:          restartOutcome.Running,
		ServerRestarted:        restartOutcome.Restarted,
		ServerRestartScheduled: restartOutcome.Scheduled,
		ServerRestartPID:       restartOutcome.ScheduledPID,
		NextAction:             nextAction,
	}, nil
}

type restartServerOutcome struct {
	Running      bool
	Restarted    bool
	Scheduled    bool
	ScheduledPID int
	Output       string
	NextAction   string
}

func (s *Service) applyServerRestart(ctx context.Context, opts SwitchOptions, warnings *[]string) restartServerOutcome {
	var outcome restartServerOutcome
	if !opts.RestartServer && !opts.DeferRestart && !opts.ForceRestart && !opts.WaitRestart {
		return outcome
	}
	ctl := s.agyController()
	if ctl == nil {
		return outcome
	}

	srvSt, srvErr := ctl.ServerStatus(ctx)
	if srvErr == nil {
		outcome.Running = srvSt.Running
		if !srvSt.Running {
			outcome.NextAction = i18n.T(
				"No shared agy server is running; exit and reopen active agy CLI sessions to use the switched account.",
				"当前未运行共享 agy server；请退出并重新打开活跃的 agy CLI 会话以使用切换后的账号。",
			)
			return outcome
		}
	}

	switch {
	case opts.ForceRestart:
		out, err := ctl.ServerRestart(ctx, true)
		outcome.Output = out
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("agy server restart --force failed: %v", err))
		} else {
			outcome.Restarted = true
			outcome.NextAction = i18n.T(
				"Shared agy server restarted (--force). Re-open any open agy TUI session to use the switched account.",
				"已强制重启共享 agy server，请重新打开活跃的 agy 会话以使用切换后的账号。",
			)
		}
	case opts.DeferRestart:
		if srvErr != nil {
			*warnings = append(*warnings, fmt.Sprintf("skipping deferred server restart (status check failed: %v)", srvErr))
			return outcome
		}
		pid, err := ctl.StartDetachedServerRestartWait()
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("scheduling agy server restart --wait failed: %v", err))
		} else {
			outcome.Scheduled = true
			outcome.ScheduledPID = pid
			outcome.NextAction = i18n.T(
				"Scheduled background `agy server restart --wait`: the shared server will restart automatically as soon as the current conversation turn finishes.",
				"已在后台排期 `agy server restart --wait`：当前对话轮次结束后将自动重启共享 agy server。",
			)
		}
	case opts.WaitRestart:
		out, err := ctl.ServerRestartWait(ctx)
		outcome.Output = out
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("agy server restart --wait failed: %v", err))
		} else {
			outcome.Restarted = true
			outcome.NextAction = i18n.T(
				"Shared agy server restarted after waiting for active turns. Re-open any open agy TUI session if needed.",
				"已等待活跃对话结束并重启共享 agy server，如需可重开 agy 会话。",
			)
		}
	case opts.RestartServer:
		out, err := ctl.ServerRestart(ctx, false)
		outcome.Output = out
		if err != nil {
			*warnings = append(*warnings, i18n.Tf(
				"agy server restart failed: %v (re-run with --force-restart or --wait-restart if conversations are active)",
				"agy server restart 失败: %v（如有活跃对话可附加 --force-restart 或 --wait-restart）",
				err,
			))
		} else {
			outcome.Restarted = true
			outcome.NextAction = i18n.T(
				"Shared agy server restarted. Re-open any open agy TUI session to use the switched account.",
				"已重启共享 agy server，请重新打开活跃的 agy 会话以使用切换后的账号。",
			)
		}
	}

	return outcome
}

// Export encrypts selected (or all) saved accounts into a passphrase-protected portable bundle.
func (s *Service) Export(aliases []string, passphrase string) ([]byte, *store.ExportSummary, error) {
	return s.Store.Export(aliases, passphrase)
}

// Import decrypts a passphrase-protected bundle into the local encrypted store.
func (s *Service) Import(data []byte, passphrase string, overwrite bool) (*store.ImportSummary, error) {
	return s.Store.Import(data, passphrase, overwrite)
}

func (s *Service) tryBackfillLive(ctx context.Context, live *keyring.LiveCredential, targetAlias string) (string, error) {
	if live == nil || len(live.PrimaryPayload()) == 0 {
		return "", nil
	}
	meta := keyring.InspectMetadata(live.PrimaryPayload())
	if matched, err := s.Store.FindByFingerprint(meta.Fingerprint); err == nil && matched != "" {
		// Live credentials are already identical to a saved snapshot.
		return "", nil
	}

	liveEmail := meta.Email
	if liveEmail == "" && s.Agy != nil {
		if st, err := s.Agy.LoginStatus(ctx); err == nil && st.SignedIn {
			liveEmail = extractEmailFromStatus(st.Output)
		}
	}

	owner := ""
	emailMatchesOther := false
	if liveEmail != "" {
		if matches, err := s.Store.FindByEmail(liveEmail); err == nil {
			if len(matches) == 1 {
				owner = matches[0]
			} else if len(matches) > 1 {
				emailMatchesOther = true
			}
		}
	}
	if owner == "" && !emailMatchesOther {
		accounts, activeAlias, err := s.Store.List()
		if err == nil && activeAlias != "" {
			for _, acc := range accounts {
				if acc.Alias != activeAlias {
					continue
				}
				// Safe fallback: backfill active_alias when emails agree, or when active_alias
				// had no email recorded yet and liveEmail does not belong to any other saved account.
				if (liveEmail != "" && strings.EqualFold(acc.Email, liveEmail)) || acc.Email == "" {
					owner = activeAlias
				}
				break
			}
		}
	}

	if owner == "" || owner == targetAlias {
		return "", nil
	}
	if _, err := s.Store.Backfill(owner, liveEmail, live); err != nil {
		return "", err
	}
	return owner, nil
}

func (s *Service) resolveCurrentOwnerAlias(ctx context.Context) string {
	accounts, activeAlias, err := s.Store.List()
	if err != nil || len(accounts) == 0 {
		return ""
	}
	if live, _, liveErr := s.Keyring.ReadLive(ctx); liveErr == nil {
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		if matched, _ := s.Store.FindByFingerprint(meta.Fingerprint); matched != "" {
			return matched
		}
		if meta.Email != "" {
			if matches, _ := s.Store.FindByEmail(meta.Email); len(matches) == 1 {
				return matches[0]
			}
		}
	}
	if s.Agy != nil {
		if st, err := s.Agy.LoginStatus(ctx); err == nil && st.SignedIn {
			if email := extractEmailFromStatus(st.Output); email != "" {
				if matches, _ := s.Store.FindByEmail(email); len(matches) == 1 {
					return matches[0]
				}
			}
		}
	}
	return activeAlias
}

func describeSelectionReason(c NextCandidate, enabledAccounts, minQuota int) string {
	if enabledAccounts == 1 {
		return i18n.T("only enabled saved account", "唯一已启用的保存账号")
	}
	if c.Exhausted {
		if !c.NextReset.IsZero() {
			return i18n.Tf(
				"all alternate accounts exhausted; soonest reset at %s",
				"其余账号均已触达限额；最早重置时间 %s",
				c.NextReset.Local().Format("2006-01-02 15:04"),
			)
		}
		return i18n.T("all alternate accounts exhausted; selected by rotation", "其余账号均已触达限额，按轮换顺序选择")
	}
	if c.BelowThreshold && minQuota > 0 {
		return i18n.Tf(
			"all alternate accounts below %d%% threshold; best remaining (%d%%)",
			"其余账号均低于 %d%% 阈值，已选余量最高者（%d%%）",
			minQuota,
			int(math.Round(c.Score*100)),
		)
	}
	if c.Priority > 0 {
		if c.QuotaKnown {
			return i18n.Tf(
				"priority %d, %d%% remaining",
				"高优先级 %d，剩余额度 %d%%",
				c.Priority,
				int(math.Round(c.Score*100)),
			)
		}
		return i18n.Tf("priority %d, quota unchecked", "高优先级 %d，额度尚未缓存", c.Priority)
	}
	if c.QuotaKnown {
		return i18n.Tf(
			"highest available quota (%d%% remaining)",
			"可用额度最高（剩余 %d%%）",
			int(math.Round(c.Score*100)),
		)
	}
	return i18n.T("quota unchecked; next in round-robin rotation", "额度尚未缓存，按轮换顺序优先选择")
}

func buildHandoffPrompt(handoffPath string) string {
	return i18n.Tf(
		"Continue the previous coding task using the handoff summary in %s. Read that file first, verify current workspace changes, and resume where we left off.",
		"请先阅读 %s 中的账号切换交接摘要，结合当前工作区改动，从之前的编码进度继续推进。",
		handoffPath,
	)
}

func extractEmailFromStatus(output string) string {
	for _, field := range strings.Fields(output) {
		cleaned := strings.Trim(field, "(),;:\"'<>[]")
		at := strings.IndexByte(cleaned, '@')
		if at > 0 && at < len(cleaned)-1 && strings.Contains(cleaned[at+1:], ".") {
			return cleaned
		}
	}
	return ""
}
