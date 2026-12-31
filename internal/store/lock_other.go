//go:build !darwin && !linux

package store

func lockFileAndRun(_ string, fn func() error) error {
	return fn()
}
