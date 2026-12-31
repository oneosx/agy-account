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
	Back          bool
}

// SwitchResult reports what changed during an account switch.
type SwitchResult struct {
	Alias                  string              `json:"alias"`
	Email                  string              `json:"email,omitempty"`
	State                  string              `json:"state"`
	Noop                   bool                `json:"noop,omitempty"`
	PreviousAlias          string              `json:"previous_alias,omitempty"`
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
	Restored      bool           `json:"restored"`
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
	QuotaDisplay     string    `json:"quota_display,omitempty"`
	QuotaFreshness   string    `json:"quota_freshness,omitempty"` // measured | estimated | stale | stale_estimated | unchecked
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
	State                  string              `json:"state"`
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
	WaitRestart    bool
	Strict         bool
	DryRun         bool
	BeforeLaunch   func(*ContinueResult)
}

// ContinueResult describes the switch and launch plan/result for `continue`.
type ContinueResult struct {
	Alias      string          `json:"alias"`
	DryRun     bool            `json:"dry_run"`
	Switch     *SwitchResult   `json:"switch,omitempty"`
	Handoff    *handoff.Result `json:"handoff,omitempty"`
	LaunchCmd  string          `json:"launch_cmd"`
	LaunchArgs []string        `json:"launch_args"`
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
	s = s.withStoreContext(ctx)
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	return s.saveCurrent(ctx, alias, email, note)
}

func (s *Service) saveCurrent(ctx context.Context, alias, email, note string) (*store.AccountMeta, []string, error) {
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

	if err := ctx.Err(); err != nil {
		return nil, warnings, err
	}
	meta, err := s.Store.Save(alias, resolvedEmail, note, live)
	if err != nil {
		return nil, warnings, err
	}
	return meta, warnings, nil
}

// LoginAndSave backs up the current login, runs official interactive login,
// and restores the previous local state if the new login is not saved.
func (s *Service) LoginAndSave(
	ctx context.Context,
	alias string,
	email string,
	note string,
	noBrowser bool,
) (*store.AccountMeta, string, error) {
	s = s.withStoreContext(ctx)
	if err := store.ValidateAlias(alias); err != nil {
		return nil, "", err
	}
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	if s.Agy == nil {
		return nil, "", errors.New("agy CLI client is not configured")
	}
	live, _, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, "", err
	}
	if live != nil {
		_, _ = s.tryBackfillLive(ctx, live, alias)
	}
	backup, err := s.Store.BackupLive("before-login-"+alias, live)
	if err != nil {
		return nil, "", fmt.Errorf("creating login recovery backup: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, backup, err
	}
	// Clear local credentials instead of invoking upstream logout, which may
	// invalidate the login we need to restore if the browser flow is canceled.
	if err := s.clearLive(ctx); err != nil {
		return nil, backup, s.rollbackError(err, live, backup)
	}
	if err := s.Agy.Login(ctx, noBrowser); err != nil {
		return nil, backup, s.rollbackError(err, live, backup)
	}
	meta, _, err := s.saveCurrent(ctx, alias, email, note)
	if err != nil {
		cause := fmt.Errorf("login succeeded but saving snapshot failed: %w", err)
		return nil, backup, s.rollbackError(cause, live, backup)
	}
	return meta, backup, nil
}

// List returns all saved accounts enriched with live credential matching.
func (s *Service) List(ctx context.Context) (*ListResult, error) {
	s = s.withStoreContext(ctx)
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
	s = s.withStoreContext(ctx)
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
	s = s.withStoreContext(ctx)
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.switchLocked(ctx, alias, opts)
}

func (s *Service) switchLocked(ctx context.Context, alias string, opts SwitchOptions) (*SwitchResult, error) {
	if opts.Back {
		if alias != "" {
			return nil, errors.New(i18n.T("--back cannot be used with an alias", "--back 不能与别名同时使用"))
		}
		previous, err := s.Store.PreviousAlias()
		if err != nil {
			return nil, err
		}
		if previous == "" {
			return nil, errors.New(i18n.T(
				"no previous account recorded; run `agy-account list` to choose an account",
				"没有已确认的上一个账号；请运行 `agy-account list` 后选择账号",
			))
		}
		alias = previous
	}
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

	credential := snapshotCredential(snap)
	prevLive, readWarnings, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, err
	}
	if len(readWarnings) == 0 && matchesCredentials(prevLive, credential) {
		if err := s.Store.ReconcileActive(alias); err != nil {
			return nil, err
		}
		return &SwitchResult{
			Alias: alias, Email: snap.Email, State: "unchanged", Noop: true,
			Sync: &keyring.SyncReport{Warnings: []string{}},
			NextAction: i18n.T(
				"Local credentials already match. No backup or restart was needed; a previously opened agy session may still need reopening.",
				"本地凭据已匹配，无需备份或重启；此前打开的 agy 会话可能仍需重开。",
			),
		}, nil
	}
	previous := s.liveAlias(prevLive)
	backfilledAlias, backfillErr := s.tryBackfillLive(ctx, prevLive, alias)
	if previous == "" {
		previous = backfilledAlias
	}
	if backfillErr != nil {
		readWarnings = append(readWarnings, fmt.Sprintf("backfilling previous account: %v", backfillErr))
	}
	backupPath, err := s.Store.BackupLive("before-switch-"+alias, prevLive)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	syncReport, err := s.Keyring.WriteLive(ctx, credential)
	if err != nil {
		return nil, s.rollbackError(err, prevLive, backupPath)
	}
	actual, verifyWarnings, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, s.rollbackError(err, prevLive, backupPath)
	}
	if !matchesCredentials(actual, credential) {
		err := errors.New(i18n.T("credentials did not match the target after writing", "写入后凭据与目标账号不匹配"))
		return nil, s.rollbackError(err, prevLive, backupPath)
	}
	if err := s.Store.RecordSwitch(alias, previous); err != nil {
		return nil, s.rollbackError(err, prevLive, backupPath)
	}

	syncReport.Warnings = append(syncReport.Warnings, readWarnings...)
	syncReport.Warnings = append(syncReport.Warnings, verifyWarnings...)
	res := &SwitchResult{
		Alias: alias, Email: snap.Email, BackfilledAlias: backfilledAlias,
		PreviousAlias: previous, BackupPath: backupPath, Sync: syncReport,
		NextAction: i18n.T(
			"Open a new agy session to use this account. For a running shared server, ensure it reloads the credentials first.",
			"重新打开 agy 使用该账号；如已运行共享服务，请先确认服务重新加载了凭据。",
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
	res.State = switchState(restartOutcome, procInfo)
	if len(verifyWarnings) > 0 && !restartOutcome.Scheduled {
		res.State = "unconfirmed"
	}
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
			LaunchCmd:  agy.FormatCommand(bin, args),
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
		WaitRestart:   opts.WaitRestart,
		Strict:        opts.Strict,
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
		LaunchCmd:  agy.FormatCommand(bin, args),
		LaunchArgs: args,
	}

	if switchRes.State == "unconfirmed" {
		return res, errors.New(i18n.T(
			"credentials were written, but agy's account could not be confirmed; check the warnings before resuming",
			"凭据已写入，但尚未确认 agy 会使用新账号；请先处理警告，再恢复会话",
		))
	}
	if s.Agy != nil {
		if opts.BeforeLaunch != nil {
			opts.BeforeLaunch(res)
		}
		if err := s.Agy.Launch(ctx, launchOpts); err != nil {
			return res, err
		}
	}

	return res, nil
}

// Usage queries `agy usage` and best-effort caches the parsed quota summary on the active/matched account.
func (s *Service) Usage(ctx context.Context, asJSON bool) (string, *store.QuotaSnapshot, string, error) {
	s = s.withStoreContext(ctx)
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return "", nil, "", err
	}
	defer unlock()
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
func (s *Service) UsageAll(ctx context.Context, force bool) (_ *UsageAllResult, retErr error) {
	s = s.withStoreContext(ctx)
	ctl := s.agyController()
	if ctl == nil {
		return nil, errors.New("agy CLI client is not configured")
	}
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	procInfo := s.detectActiveProcesses(ctx)
	if procInfo.Count > 0 && !force {
		return nil, errors.New(i18n.Tf(
			"%d active agy process(es) detected (PIDs: %v); exit them before running `usage --all` so credentials are not overwritten (or pass --force)",
			"检测到 %d 个活跃 agy 进程（PID: %v）；运行 `usage --all` 需临时轮换凭据，请先退出活跃会话（或附加 --force）",
			procInfo.Count,
			procInfo.PIDs,
		))
	}

	accounts, _, err := s.Store.List()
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

	origLive, warnings, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, err
	}
	originalAlias := s.liveAlias(origLive)
	if backfilled, err := s.tryBackfillLive(ctx, origLive, ""); err == nil && backfilled != "" {
		originalAlias = backfilled
	}
	backupPath, err := s.Store.BackupLive("before-usage-all", origLive)
	if err != nil {
		return nil, err
	}
	res := &UsageAllResult{
		BackupPath: backupPath,
		Total:      len(enabled),
		Accounts:   make([]UsageAllItem, 0, len(enabled)),
		Warnings:   warnings,
	}

	changed := false
	defer func() {
		if changed {
			if err := s.restoreLive(origLive); err != nil {
				rerr := restoreError(err, backupPath)
				res.Warnings = append(res.Warnings, rerr.Error())
				retErr = errors.Join(retErr, rerr)
				return
			}
		}
		res.Restored, res.RestoredAlias = true, originalAlias
		if retErr != nil && changed {
			retErr = fmt.Errorf("%w (%s)", retErr, i18n.T("previous local login restored", "已恢复原本地登录态"))
		}
	}()

	for _, acc := range enabled {
		if err := ctx.Err(); err != nil {
			return res, err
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

		credential := snapshotCredential(snap)
		changed = true // WriteLive can change some mirrors even when it returns an error.
		_, wErr := s.Keyring.WriteLive(ctx, credential)
		if wErr == nil {
			actual, warnings, readErr := s.readBeforeChange(ctx)
			if readErr != nil || len(warnings) > 0 || !matchesCredentials(actual, credential) {
				wErr = errors.New(i18n.T("could not confirm the temporary account", "无法确认临时切换的账号"))
			}
		}
		if wErr != nil {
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

		quota, pErr := ParseQuotaOutput(out, time.Now().UTC())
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

	return res, ctx.Err()
}

// SelectNext picks the best next enabled saved account based on priority, cached quota threshold, and LRU rotation.
func (s *Service) SelectNext(ctx context.Context, opts NextOptions) (*NextResult, error) {
	s = s.withStoreContext(ctx)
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
		eval := evaluateQuota(acc.Quota, opts.Group, now)
		score := eval.Score
		known := eval.Known
		exhausted := eval.Exhausted
		nextReset := eval.NextReset
		belowThreshold := exhausted || (known && score+0.0001 < thresholdFrac)
		if minQuota > 0 && !eval.verified() {
			// Unchecked, stale, or reset-estimated quotas must not silently satisfy a minimum threshold.
			belowThreshold = true
		}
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
			QuotaDisplay:    QuotaDisplay(acc.Quota, now),
			QuotaFreshness:  quotaFreshnessFromEval(eval),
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

	// If --if-low is set and current enabled account still has a verified, fresh quota meeting
	// the minimum threshold, keep it. Stale/estimated/unchecked values never trigger a silent skip.
	if opts.OnlyIfLow && currentCand != nil && !currentCand.Disabled &&
		currentCand.QuotaKnown && candidateFreshness(*currentCand) == quotaFreshnessMeasured &&
		!currentCand.BelowThreshold {
		reason := i18n.Tf(
			"current account %q still has %d%% remaining (>= %d%% threshold); switch skipped",
			"当前账号 %q 剩余额度 %d%%（达到 %d%% 阈值），无需切换",
			currentCand.Alias,
			int(math.Round(currentCand.Score*100)),
			minQuota,
		)
		if strings.TrimSpace(currentCand.QuotaDisplay) != "" {
			reason += i18n.T("; quota: ", "；额度：") + currentCand.QuotaDisplay
		}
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
		if ra, rb := quotaFreshnessRank(candidateFreshness(a)), quotaFreshnessRank(candidateFreshness(b)); ra != rb {
			if ra < rb {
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
	exclusions := selectionExclusions{}
	for _, c := range candidates {
		if c.Disabled {
			exclusions.Disabled++
			continue
		}
		if c.Alias == selected.Alias {
			continue
		}
		if enabledCount > 1 && c.CurrentlyActive {
			continue
		}
		switch {
		case c.Exhausted:
			exclusions.Exhausted++
		case candidateFreshness(c) != quotaFreshnessMeasured:
			exclusions.Unverified++
		case c.BelowThreshold:
			exclusions.BelowThreshold++
		}
	}
	if opts.OnlyIfLow && currentCand != nil && !currentCand.Disabled {
		exclusions.CurrentAlias = currentCand.Alias
		exclusions.CurrentDisplay = currentCand.QuotaDisplay
		switch {
		case !currentCand.QuotaKnown:
			exclusions.CurrentNote = quotaFreshnessUnchecked
		case candidateFreshness(*currentCand) != quotaFreshnessMeasured:
			exclusions.CurrentNote = candidateFreshness(*currentCand)
		case currentCand.BelowThreshold:
			exclusions.CurrentNote = "below_threshold"
		}
	}
	reason := describeSelectionReason(selected, enabledCount, minQuota, exclusions)
	blocked := minQuota > 0 && selected.BelowThreshold
	if blocked {
		reason = i18n.Tf(
			"No account has verified quota meeting the %d%% threshold; no switch performed. Recheck quota or switch explicitly. Candidate %q: %s",
			"没有已确认达到 %d%% 的账号，未切换。请刷新额度或明确指定账号。候选 %q：%s",
			minQuota, selected.Alias, selected.QuotaDisplay,
		) + formatSelectionExclusions(exclusions, minQuota)
	}
	selected.SelectionComment = reason

	return &NextResult{
		CurrentAlias: current,
		Group:        strings.TrimSpace(opts.Group),
		MinQuota:     minQuota,
		Skipped:      blocked,
		Selected:     &selected,
		Candidates:   candidates,
		Reason:       reason,
	}, nil
}

// SwitchNext selects the next recommended account and switches to it unless dryRun or skipped.
func (s *Service) SwitchNext(ctx context.Context, nextOpts NextOptions, switchOpts SwitchOptions, dryRun bool) (*NextResult, error) {
	s = s.withStoreContext(ctx)
	if !dryRun {
		unlock, err := s.Store.LockLive(ctx)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	plan, err := s.SelectNext(ctx, nextOpts)
	if err != nil {
		return nil, err
	}
	if nextOpts.OnlyIfLow {
		live, _, _ := s.Keyring.ReadLive(ctx)
		current := s.liveAlias(live)
		verified := false
		for _, candidate := range plan.Candidates {
			if candidate.Alias == current && candidate.QuotaFreshness == quotaFreshnessMeasured {
				verified = true
				break
			}
		}
		if !verified {
			plan.Skipped = true
			plan.Reason = i18n.T(
				"Did not switch: the current account or its latest quota could not be verified. Run `agy-account usage` or choose an account explicitly.",
				"未切换：当前账号或额度尚未确认。请运行 `agy-account usage` 刷新，或明确选择账号。",
			)
		}
	}
	if dryRun || plan.Skipped || plan.Selected == nil {
		return plan, nil
	}
	sw, err := s.switchLocked(ctx, plan.Selected.Alias, switchOpts)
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
	s = s.withStoreContext(ctx)
	savedAlias := strings.TrimSpace(saveAsAlias)
	if savedAlias != "" {
		if err := store.ValidateAlias(savedAlias); err != nil {
			return nil, err
		}
	}
	unlock, err := s.Store.LockLive(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	snap, info, err := s.Store.GetBackupSnapshot(target)
	if err != nil {
		return nil, err
	}
	prevLive, warnings, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, err
	}
	safetyBackup, err := s.Store.BackupLive("before-restore", prevLive)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cred := snapshotCredential(snap)
	syncReport, err := s.Keyring.WriteLive(ctx, cred)
	if err != nil {
		return nil, s.rollbackError(err, prevLive, safetyBackup)
	}
	actual, verifyWarnings, err := s.readBeforeChange(ctx)
	if err != nil {
		return nil, s.rollbackError(err, prevLive, safetyBackup)
	}
	if !matchesCredentials(actual, cred) {
		err := errors.New(i18n.T("credentials did not match the backup after writing", "写入后凭据与备份不匹配"))
		return nil, s.rollbackError(err, prevLive, safetyBackup)
	}
	if savedAlias != "" {
		_, err = s.Store.Save(savedAlias, snap.Email, "restored from "+info.Name, actual)
	} else {
		err = s.Store.RecordSwitch(s.liveAlias(actual), s.liveAlias(prevLive))
	}
	if err != nil {
		return nil, s.rollbackError(err, prevLive, safetyBackup)
	}

	syncReport.Warnings = append(syncReport.Warnings, warnings...)
	syncReport.Warnings = append(syncReport.Warnings, verifyWarnings...)
	outcome := s.applyServerRestart(ctx, opts, &syncReport.Warnings)
	state := switchState(outcome, s.detectActiveProcesses(ctx))
	if len(verifyWarnings) > 0 && !outcome.Scheduled {
		state = "unconfirmed"
	}
	if outcome.NextAction == "" {
		outcome.NextAction = i18n.T(
			"Open a new agy session to use restored credentials. If using the shared server, reload it first.",
			"重新打开 agy 以使用恢复后的凭据；如使用共享服务，请先让服务重新加载凭据。",
		)
	}
	return &RestoreBackupResult{
		Backup: info, SavedAlias: savedAlias, State: state,
		BackupPath: safetyBackup, Sync: syncReport,
		ServerRunning: outcome.Running, ServerRestarted: outcome.Restarted,
		ServerRestartScheduled: outcome.Scheduled, ServerRestartPID: outcome.ScheduledPID,
		NextAction: outcome.NextAction,
	}, nil
}

type restartServerOutcome struct {
	Running      bool
	Restarted    bool
	Scheduled    bool
	Failed       bool
	ScheduledPID int
	Output       string
	NextAction   string
}

func (s *Service) applyServerRestart(ctx context.Context, opts SwitchOptions, warnings *[]string) restartServerOutcome {
	var outcome restartServerOutcome
	wantsRestart := opts.RestartServer || opts.DeferRestart || opts.ForceRestart || opts.WaitRestart
	if !wantsRestart {
		return outcome
	}
	ctl := s.agyController()
	if ctl == nil {
		return outcome
	}
	fail := func(err error) restartServerOutcome {
		outcome.Failed = true
		*warnings = append(*warnings, err.Error())
		outcome.NextAction = i18n.T(
			"Check `agy server status`. If a shared server is running, run `agy server restart --wait` before reopening the session.",
			"请运行 `agy server status` 检查共享服务；若正在运行，重开会话前请执行 `agy server restart --wait`。",
		)
		return outcome
	}

	status, err := ctl.ServerStatus(ctx)
	if err == nil {
		outcome.Running = status.Running
		if !status.Running {
			outcome.NextAction = i18n.T(
				"No shared agy server is running; open a new agy session to use the local credentials.",
				"未运行共享 agy server；请重新打开 agy 使用本地凭据。",
			)
			return outcome
		}
	} else if !opts.ForceRestart {
		return fail(fmt.Errorf("agy server status: %w", err))
	}
	if opts.DeferRestart && !opts.ForceRestart {
		pid, err := ctl.StartDetachedServerRestartWait()
		if err != nil {
			return fail(fmt.Errorf("scheduling agy server restart --wait: %w", err))
		}
		outcome.Scheduled, outcome.ScheduledPID = true, pid
		outcome.NextAction = i18n.T(
			"Shared server restart is queued with `--wait`. It has not finished yet; reopen an old session if it still uses the previous account.",
			"共享服务已排期等待重启，尚未完成；旧会话若仍在使用原账号，请在重启后重新打开。",
		)
		return outcome
	}
	if opts.WaitRestart && !opts.ForceRestart {
		outcome.Output, err = ctl.ServerRestartWait(ctx)
	} else {
		outcome.Output, err = ctl.ServerRestart(ctx, opts.ForceRestart)
	}
	if err != nil {
		return fail(fmt.Errorf("agy server restart: %w", err))
	}
	outcome.Restarted = true
	outcome.NextAction = i18n.T(
		"The shared server restarted. Reopen any old agy session if it still uses the previous account.",
		"共享服务已重启；旧 agy 会话若仍使用原账号，请重新打开。",
	)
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
	if liveEmail != "" {
		if matches, err := s.Store.FindByEmail(liveEmail); err == nil && len(matches) == 1 {
			owner = matches[0]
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
	accounts, _, err := s.Store.List()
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
	return ""
}

func describeSelectionReason(c NextCandidate, enabledAccounts, minQuota int, exclusions ...selectionExclusions) string {
	var ex selectionExclusions
	if len(exclusions) > 0 {
		ex = exclusions[0]
	}
	return buildSelectionReason(c, enabledAccounts, minQuota, ex)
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
