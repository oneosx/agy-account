package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"agy-account/internal/i18n"
	"agy-account/internal/store"
)

//go:embed completions/agy-account.bash
var bashCompletionScript string

//go:embed completions/agy-account.zsh
var zshCompletionScript string

//go:embed completions/agy-account.fish
var fishCompletionScript string

type completionFlagKind int

const (
	completionFlagBool completionFlagKind = iota
	completionFlagValue
	completionFlagGroup
	completionFlagRestartMode
	completionFlagAliases
	completionFlagAccountAlias
)

type completionFlag struct {
	name  string
	short bool
	kind  completionFlagKind
}

func (f completionFlag) display() string {
	if f.short {
		return "-" + f.name
	}
	return "--" + f.name
}

var completionTopLevelCommands = []string{
	"save", "login", "list", "ls", "status", "config",
	"switch", "use", "next", "continue", "resume", "handoff",
	"backup", "backups", "export", "import", "doctor", "stats",
	"edit", "disable", "enable", "remove", "rm", "delete",
	"rename", "mv", "usage", "mcp", "hook", "completion",
	"version", "help",
}

var completionCommandAliases = map[string]string{
	"ls":      "list",
	"use":     "switch",
	"resume":  "continue",
	"backups": "backup",
	"rm":      "remove",
	"delete":  "remove",
	"mv":      "rename",
}

var completionRestartFlags = []completionFlag{
	{name: "restart", kind: completionFlagBool},
	{name: "no-restart", kind: completionFlagBool},
	{name: "force-restart", kind: completionFlagBool},
	{name: "wait-restart", kind: completionFlagBool},
}

func completionFlagsFor(command string) []completionFlag {
	switch command {
	case "switch":
		flags := []completionFlag{{name: "back", kind: completionFlagBool}}
		flags = append(flags, completionRestartFlags...)
		return append(flags,
			completionFlag{name: "strict", kind: completionFlagBool},
			completionFlag{name: "dry-run", kind: completionFlagBool},
			completionFlag{name: "json", kind: completionFlagBool},
		)
	case "next":
		flags := []completionFlag{
			{name: "group", kind: completionFlagGroup},
			{name: "min-quota", kind: completionFlagValue},
			{name: "if-low", kind: completionFlagBool},
		}
		flags = append(flags, completionRestartFlags...)
		return append(flags,
			completionFlag{name: "strict", kind: completionFlagBool},
			completionFlag{name: "dry-run", kind: completionFlagBool},
			completionFlag{name: "json", kind: completionFlagBool},
		)
	case "continue":
		flags := []completionFlag{
			{name: "conversation", kind: completionFlagValue},
			{name: "r", short: true, kind: completionFlagValue},
			{name: "model", kind: completionFlagValue},
			{name: "next", kind: completionFlagBool},
			{name: "group", kind: completionFlagGroup},
			{name: "min-quota", kind: completionFlagValue},
			{name: "handoff", kind: completionFlagBool},
			{name: "handoff-out", kind: completionFlagValue},
			{name: "max-messages", kind: completionFlagValue},
		}
		flags = append(flags, completionRestartFlags...)
		return append(flags,
			completionFlag{name: "strict", kind: completionFlagBool},
			completionFlag{name: "dry-run", kind: completionFlagBool},
			completionFlag{name: "json", kind: completionFlagBool},
		)
	case "backup-restore":
		flags := []completionFlag{{name: "save-as", kind: completionFlagValue}}
		flags = append(flags, completionRestartFlags...)
		return append(flags, completionFlag{name: "json", kind: completionFlagBool})
	case "backup-list":
		return []completionFlag{{name: "json", kind: completionFlagBool}}
	case "save":
		return []completionFlag{
			{name: "email", kind: completionFlagValue},
			{name: "note", kind: completionFlagValue},
			{name: "json", kind: completionFlagBool},
		}
	case "login":
		return []completionFlag{
			{name: "email", kind: completionFlagValue},
			{name: "note", kind: completionFlagValue},
			{name: "no-browser", kind: completionFlagBool},
		}
	case "list":
		return []completionFlag{
			{name: "json", kind: completionFlagBool},
			{name: "verbose", kind: completionFlagBool},
		}
	case "status", "doctor":
		return []completionFlag{{name: "json", kind: completionFlagBool}}
	case "config":
		return []completionFlag{
			{name: "group", kind: completionFlagGroup},
			{name: "min-quota", kind: completionFlagValue},
			{name: "restart", kind: completionFlagRestartMode},
			{name: "reset", kind: completionFlagBool},
			{name: "json", kind: completionFlagBool},
		}
	case "handoff":
		return []completionFlag{
			{name: "conversation", kind: completionFlagValue},
			{name: "r", short: true, kind: completionFlagValue},
			{name: "target", kind: completionFlagAccountAlias},
			{name: "out", kind: completionFlagValue},
			{name: "max-messages", kind: completionFlagValue},
			{name: "json", kind: completionFlagBool},
		}
	case "export":
		return []completionFlag{
			{name: "aliases", kind: completionFlagAliases},
			{name: "passphrase", kind: completionFlagValue},
			{name: "json", kind: completionFlagBool},
		}
	case "import":
		return []completionFlag{
			{name: "passphrase", kind: completionFlagValue},
			{name: "overwrite", kind: completionFlagBool},
			{name: "json", kind: completionFlagBool},
		}
	case "stats":
		return []completionFlag{
			{name: "days", kind: completionFlagValue},
			{name: "json", kind: completionFlagBool},
		}
	case "edit":
		return []completionFlag{
			{name: "email", kind: completionFlagValue},
			{name: "note", kind: completionFlagValue},
			{name: "priority", kind: completionFlagValue},
			{name: "disable", kind: completionFlagBool},
			{name: "enable", kind: completionFlagBool},
			{name: "json", kind: completionFlagBool},
		}
	case "usage":
		return []completionFlag{
			{name: "all", kind: completionFlagBool},
			{name: "force", kind: completionFlagBool},
			{name: "json", kind: completionFlagBool},
		}
	default:
		return nil
	}
}

var completionKnownCommands = map[string]bool{
	"save": true, "login": true, "list": true, "status": true, "config": true,
	"switch": true, "next": true, "continue": true, "handoff": true,
	"backup": true, "export": true, "import": true, "doctor": true, "stats": true,
	"edit": true, "disable": true, "enable": true, "remove": true, "rename": true,
	"usage": true, "mcp": true, "hook": true, "completion": true,
	"version": true, "help": true,
}

func canonicalCompletionCommand(name string) (string, bool) {
	if completionKnownCommands[name] {
		return name, true
	}
	if canonical, ok := completionCommandAliases[name]; ok {
		return canonical, true
	}
	return "", false
}

// runCompletion prints the completion script for bash, zsh, or fish.
func runCompletion(args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New(i18n.T(
			"usage: agy-account completion bash|zsh|fish",
			"用法: agy-account completion bash|zsh|fish",
		))
	}
	var script string
	switch args[0] {
	case "bash":
		script = bashCompletionScript
	case "zsh":
		script = zshCompletionScript
	case "fish":
		script = fishCompletionScript
	default:
		return errors.New(i18n.Tf(
			"unknown shell %q (supported: bash, zsh, fish)",
			"未知 shell %q（支持: bash、zsh、fish）",
			args[0],
		))
	}
	_, err := io.WriteString(stdout, script)
	return err
}

// runComplete prints newline-separated completion candidates for the words up to
// the cursor. The last argument is the current partial word (possibly empty).
// It only reads saved aliases from the local index via store.Open("").List();
// it never touches the keyring, network, or the agy CLI.
func runComplete(args []string, stdout io.Writer) error {
	aliases := savedAliasesForCompletion()
	for _, candidate := range completeCandidates(args, aliases) {
		if _, err := fmt.Fprintln(stdout, candidate); err != nil {
			return err
		}
	}
	return nil
}

func savedAliasesForCompletion() []string {
	st, err := store.Open("")
	if err != nil {
		return nil
	}
	accounts, _, err := st.List()
	if err != nil {
		return nil
	}
	aliases := make([]string, 0, len(accounts))
	for _, acc := range accounts {
		if alias := strings.TrimSpace(acc.Alias); alias != "" {
			aliases = append(aliases, alias)
		}
	}
	slices.Sort(aliases)
	return aliases
}

func completeCandidates(args []string, aliases []string) []string {
	partial := ""
	var preceding []string
	if len(args) > 0 {
		partial = args[len(args)-1]
		preceding = args[:len(args)-1]
	}

	if len(preceding) == 0 {
		if strings.HasPrefix(partial, "-") {
			return filterCompletionCandidates([]string{"-h", "--help", "-v", "--version"}, partial)
		}
		return filterCompletionCandidates(completionTopLevelCommands, partial)
	}

	command, ok := canonicalCompletionCommand(preceding[0])
	if !ok {
		return nil
	}
	rest := preceding[1:]
	switch command {
	case "backup":
		return completeBackupCommand(rest, partial, aliases)
	case "completion":
		return completeFixedSubcommand(rest, partial, []string{"bash", "zsh", "fish"})
	case "hook":
		return completeFixedSubcommand(rest, partial, []string{"session-start"})
	default:
		return completeCommandArgs(command, rest, partial, aliases)
	}
}

func completeFixedSubcommand(rest []string, partial string, subcommands []string) []string {
	if len(rest) > 0 || strings.HasPrefix(partial, "-") {
		return nil
	}
	return filterCompletionCandidates(subcommands, partial)
}

func completeBackupCommand(rest []string, partial string, aliases []string) []string {
	if len(rest) == 0 {
		if strings.HasPrefix(partial, "-") {
			return nil
		}
		return filterCompletionCandidates([]string{"list", "ls", "restore"}, partial)
	}

	switch rest[0] {
	case "list", "ls":
		return completeWithFlags(completionFlagsFor("backup-list"), rest[1:], partial, aliases, nil)
	case "restore":
		return completeWithFlags(completionFlagsFor("backup-restore"), rest[1:], partial, aliases, func(ctx completionScan) []string {
			if len(ctx.positionals) == 0 {
				return filterCompletionCandidates([]string{"latest"}, partial)
			}
			return nil
		})
	default:
		return nil
	}
}

func completeCommandArgs(command string, rest []string, partial string, aliases []string) []string {
	return completeWithFlags(completionFlagsFor(command), rest, partial, aliases, func(ctx completionScan) []string {
		return completePositionalAliases(command, ctx, partial, aliases)
	})
}

func completePositionalAliases(command string, ctx completionScan, partial string, aliases []string) []string {
	switch command {
	case "switch":
		if ctx.usedFlags["back"] || len(ctx.positionals) > 0 {
			return nil
		}
		return filterCompletionCandidates(aliases, partial)
	case "continue":
		if ctx.usedFlags["next"] || len(ctx.positionals) > 0 {
			return nil
		}
		return filterCompletionCandidates(aliases, partial)
	case "edit", "disable", "enable", "remove", "rename":
		if len(ctx.positionals) > 0 {
			return nil
		}
		return filterCompletionCandidates(aliases, partial)
	default:
		return nil
	}
}

type completionScan struct {
	positionals     []string
	usedFlags       map[string]bool
	pendingFlag     *completionFlag
	afterDoubleDash bool
}

func scanCompletionArgs(args []string, flags []completionFlag) completionScan {
	result := completionScan{usedFlags: make(map[string]bool)}
	byName := make(map[string]completionFlag, len(flags))
	for _, flag := range flags {
		byName[flag.name] = flag
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if result.afterDoubleDash {
			result.positionals = append(result.positionals, arg)
			continue
		}
		if arg == "--" {
			result.afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, _, hasInlineValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
			if flag, ok := byName[name]; ok {
				result.usedFlags[flag.name] = true
				if flag.kind != completionFlagBool && !hasInlineValue {
					if i == len(args)-1 {
						pending := flag
						result.pendingFlag = &pending
					} else {
						i++
					}
				}
			}
			continue
		}
		result.positionals = append(result.positionals, arg)
	}
	return result
}

func completeWithFlags(
	flags []completionFlag,
	rest []string,
	partial string,
	aliases []string,
	positional func(completionScan) []string,
) []string {
	ctx := scanCompletionArgs(rest, flags)

	if ctx.pendingFlag != nil {
		return completeFlagValue(*ctx.pendingFlag, partial, aliases, "")
	}

	if !ctx.afterDoubleDash && strings.HasPrefix(partial, "-") {
		if prefix, name, value, ok := splitInlineFlagValue(partial); ok {
			flag, exists := findCompletionFlag(flags, name)
			if !exists || flag.kind == completionFlagBool {
				return nil
			}
			return completeFlagValue(flag, value, aliases, prefix)
		}
		return suggestCompletionFlags(flags, partial, ctx.usedFlags)
	}

	if positional != nil {
		if suggestions := positional(ctx); len(suggestions) > 0 {
			return suggestions
		}
	}
	if partial == "" {
		return suggestCompletionFlags(flags, partial, ctx.usedFlags)
	}
	return nil
}

func completeFlagValue(flag completionFlag, valuePrefix string, aliases []string, outputPrefix string) []string {
	var values []string
	switch flag.kind {
	case completionFlagGroup:
		values = filterCompletionCandidates([]string{"gemini", "3p", "all"}, valuePrefix)
	case completionFlagRestartMode:
		values = filterCompletionCandidates([]string{"auto", "wait", "never"}, valuePrefix)
	case completionFlagAliases:
		values = completeAliasList(aliases, valuePrefix)
	case completionFlagAccountAlias:
		values = filterCompletionCandidates(aliases, valuePrefix)
	default:
		return nil
	}
	if outputPrefix == "" {
		return values
	}
	prefixed := make([]string, len(values))
	for i, value := range values {
		prefixed[i] = outputPrefix + value
	}
	return prefixed
}

func completeAliasList(aliases []string, valuePrefix string) []string {
	if idx := strings.LastIndexByte(valuePrefix, ','); idx >= 0 {
		base := valuePrefix[:idx+1]
		matches := filterCompletionCandidates(aliases, valuePrefix[idx+1:])
		completed := make([]string, len(matches))
		for i, match := range matches {
			completed[i] = base + match
		}
		return completed
	}
	return filterCompletionCandidates(aliases, valuePrefix)
}

func splitInlineFlagValue(partial string) (prefix, name, value string, ok bool) {
	if !strings.HasPrefix(partial, "-") || partial == "-" || partial == "--" {
		return "", "", "", false
	}
	eq := strings.IndexByte(partial, '=')
	if eq < 0 {
		return "", "", "", false
	}
	name = strings.TrimLeft(partial[:eq], "-")
	if name == "" {
		return "", "", "", false
	}
	return partial[:eq+1], name, partial[eq+1:], true
}

func findCompletionFlag(flags []completionFlag, name string) (completionFlag, bool) {
	for _, flag := range flags {
		if flag.name == name {
			return flag, true
		}
	}
	return completionFlag{}, false
}

func suggestCompletionFlags(flags []completionFlag, partial string, used map[string]bool) []string {
	out := make([]string, 0, len(flags))
	for _, flag := range flags {
		if used[flag.name] {
			continue
		}
		display := flag.display()
		if strings.HasPrefix(display, partial) {
			out = append(out, display)
		}
	}
	return out
}

func filterCompletionCandidates(candidates []string, prefix string) []string {
	out := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if !strings.HasPrefix(candidate, prefix) || seen[candidate] {
			continue
		}
		seen[candidate] = true
		out = append(out, candidate)
	}
	return out
}
