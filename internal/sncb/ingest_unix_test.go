//go:build !windows

package sncb

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO passed as --file is refused before it is opened: opening one with no writer blocks.
func TestIngestRefusesFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "input.csv")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	d := testDeps(t, nil)
	d.Fetch = fixtureFetch(t, map[string]servedResponse{pointsURL: {200, ptr("@infrabel/points.json")}}, false, nil)
	done := make(chan map[string]any, 1)
	go func() {
		_, doc := runCLI(t, []string{"ingest", "--month", "2026-10", "--file", fifo, "--store", filepath.Join(dir, "store")}, d)
		done <- doc
	}()
	select {
	case doc := <-done:
		e := doc["error"].(map[string]any)
		if e["code"] != "input_error" || e["message"] != "--file: "+fifo+" is not a file" {
			t.Fatalf("got %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ingest blocked opening a FIFO")
	}
}
