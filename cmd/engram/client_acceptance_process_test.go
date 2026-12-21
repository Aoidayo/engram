//go:build engramclient && cgo

package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// TestClientAcceptanceProcess runs the real core in an externally controlled
// process so the acceptance harness can terminate and restart it with the same data.
func TestClientAcceptanceProcess(t *testing.T) {
	dir := os.Getenv("ENGRAM_ACCEPTANCE_DIR")
	if dir == "" {
		t.Skip("requires an isolated acceptance directory")
	}
	port, stop, err := startClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(signals)
	if err := os.WriteFile(filepath.Join(dir, "acceptance-ready"), []byte(strconv.Itoa(port)), 0600); err != nil {
		t.Fatal(err)
	}
	<-signals
}
