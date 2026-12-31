package main

import (
	"bytes"
	"io"
	"os"
)

type terminalOutput struct {
	file *os.File
}

func (w terminalOutput) Write(p []byte) (int, error) {
	if !bytes.ContainsRune(p, '\n') || !terminalNeedsCarriageReturn(w.file) {
		return w.file.Write(p)
	}
	out := make([]byte, 0, len(p)+bytes.Count(p, []byte{'\n'}))
	for i, b := range p {
		if b == '\n' && (i == 0 || p[i-1] != '\r') {
			out = append(out, '\r')
		}
		out = append(out, b)
	}
	n, err := w.file.Write(out)
	if n == len(out) {
		return len(p), err
	}
	if err == nil {
		err = io.ErrShortWrite
	}
	consumed := 0
	for i, b := range p {
		if b == '\n' && (i == 0 || p[i-1] != '\r') {
			n--
		}
		if n <= 0 {
			break
		}
		consumed++
		n--
	}
	return consumed, err
}
