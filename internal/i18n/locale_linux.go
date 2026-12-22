//go:build !darwin

package i18n

func detectPlatformLocale() (Lang, bool) {
	return "", false
}
