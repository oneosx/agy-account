//go:build !linux && !darwin

package main

import "os"

func terminalNeedsCarriageReturn(_ *os.File) bool { return false }
