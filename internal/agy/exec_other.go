//go:build !darwin && !linux

package agy

import "os/exec"

func configureDetachedCmd(_ *exec.Cmd) {}
