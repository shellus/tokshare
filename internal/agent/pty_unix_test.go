//go:build linux || darwin

package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunInPTY_UnixPTYAndGroupKill(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started.txt")
	script := filepath.Join(dir, "fake-agy.sh")
	content := "#!/bin/sh\necho ok > \"" + marker + "\"\nsleep 30 &\nwait\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runInPTY(ctx, script, dir, os.Environ())
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if _, err := os.Stat(marker); err != nil {
		cancel()
		<-done
		t.Fatalf("Unix PTY script did not create marker: %v", err)
	}

	cancelAt := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if elapsed := time.Since(cancelAt); elapsed > 4*time.Second {
			t.Fatalf("Unix PTY cancel took too long: %v", elapsed)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("runInPTY did not exit after ctx cancel")
	}
}
