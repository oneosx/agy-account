//go:build !darwin && !linux

package main

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

func readPassphraseLine(_ io.Reader, reader *bufio.Reader, _ io.Writer) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
