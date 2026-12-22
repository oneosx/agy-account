//go:build darwin

package i18n

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func detectPlatformLocale() (Lang, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	// Check AppleLanguages first (ordered user preference list), then AppleLocale.
	if out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			cleaned := strings.Trim(strings.TrimSpace(line), `",() `)
			if cleaned == "" {
				continue
			}
			if lang, ok := DetectFromLocale(cleaned); ok {
				return lang, true
			}
		}
	}

	if out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleLocale").Output(); err == nil {
		if lang, ok := DetectFromLocale(string(out)); ok {
			return lang, true
		}
	}

	return "", false
}
