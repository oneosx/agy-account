package i18n

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Lang represents a supported display language.
type Lang string

const (
	// LangEN is English.
	LangEN Lang = "en"
	// LangZH is Simplified Chinese.
	LangZH Lang = "zh"
)

var (
	detectOnce sync.Once
	cachedLang Lang
)

// Detect returns the active display language based on environment variables
// (AGY_ACCOUNT_LANG, LC_ALL, LC_MESSAGES, LANG, LANGUAGE) and OS defaults on macOS.
func Detect() Lang {
	detectOnce.Do(func() {
		cachedLang = detectSystemLang()
	})
	return cachedLang
}

// ResetForTest clears the cached detection result for tests.
func ResetForTest() {
	detectOnce = sync.Once{}
	cachedLang = ""
}

// DetectFromLocale parses a raw locale string (e.g., "zh_CN.UTF-8", "zh-Hans", "en_US")
// into LangZH or LangEN. Returns ok=false for empty or generic "C"/"POSIX" locales.
func DetectFromLocale(raw string) (Lang, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	// LANGUAGE can be colon-separated like "zh_CN:zh:en_US".
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	lower := strings.ToLower(s)
	if lower == "c" || lower == "posix" || strings.HasPrefix(lower, "c.") {
		return "", false
	}
	if strings.HasPrefix(lower, "zh") {
		return LangZH, true
	}
	return LangEN, true
}

func detectSystemLang() Lang {
	for _, envKey := range []string{"AGY_ACCOUNT_LANG", "LC_ALL", "LC_MESSAGES", "LANG", "LANGUAGE"} {
		if lang, ok := DetectFromLocale(os.Getenv(envKey)); ok {
			return lang
		}
	}
	if lang, ok := detectPlatformLocale(); ok {
		return lang
	}
	return LangEN
}

// IsZH reports whether the detected language is Chinese.
func IsZH() bool {
	return Detect() == LangZH
}

// T picks the English or Chinese string based on the detected system language.
func T(en, zh string) string {
	if Detect() == LangZH {
		return zh
	}
	return en
}

// Tf formats either the English or Chinese template based on the detected system language.
func Tf(en, zh string, args ...any) string {
	return fmt.Sprintf(T(en, zh), args...)
}
