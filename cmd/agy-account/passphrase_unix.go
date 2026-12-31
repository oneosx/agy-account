//go:build darwin || linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func readPassphraseLine(rawStdin io.Reader, reader *bufio.Reader, stderr io.Writer) (string, error) {
	if f, ok := rawStdin.(*os.File); ok {
		if info, err := f.Stat(); err == nil && (info.Mode()&os.ModeCharDevice) != 0 {
			if _, lookErr := exec.LookPath("stty"); lookErr == nil {
				cmdOff := exec.Command("stty", "-echo")
				cmdOff.Stdin = f
				if err := cmdOff.Run(); err == nil {
					defer func() {
						cmdOn := exec.Command("stty", "echo")
						cmdOn.Stdin = f
						_ = cmdOn.Run()
						fmt.Fprintln(stderr)
					}()
				}
			}
		}
	}

	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
