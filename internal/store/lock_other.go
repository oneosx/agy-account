//go:build !darwin && !linux

package store

import (
	"context"
	"errors"
)

func lockFileAndRun(_ string, fn func() error) error {
	return fn()
}

func acquireLiveLock(_ context.Context, _ string) (func(), error) {
	return nil, errors.New("live credential operations require Linux or macOS")
}
