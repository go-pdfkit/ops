//go:build unix

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// -model names a FIFO: stat-then-ReadFile waits for a writer for ever. It must
// be refused without being opened, and answer within seconds.
func TestOCRModelFIFOIsRefused(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFOs here:", err)
	}
	out := filepath.Join(t.TempDir(), "out.pdf")
	in := scanFixture(t)
	done := make(chan string, 1)
	go func() {
		code, _, msg := exec("ocr", "-model", fifo, in, out)
		if code == 0 {
			msg = "accepted"
		}
		done <- msg
	}()
	select {
	case msg := <-done:
		if !strings.Contains(msg, "not a regular file") {
			t.Errorf("a FIFO as -model: %q", msg)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("-model on a FIFO blocks")
	}
}
