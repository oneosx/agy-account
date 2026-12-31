//go:build !darwin && !linux

package main

import "os"

func notifySignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
