//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestUninstallWaitsForTheStoreLock(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	f, err := os.OpenFile(filepath.Join(e.data, ".store.lock"), os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	// Not e.run: it may call t.Fatal, which only the test goroutine may.
	cmd := exec.Command(e.bin, "uninstall", "demo", "--yes")
	cmd.Dir = e.repo
	cmd.Env = []string{
		"HOME=" + e.home,
		"SIDESHOW_HOME=" + e.data,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(e.home, ".claude"),
		"PATH=" + os.Getenv("PATH"),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("uninstall ran while the store was locked: %v", err)
	case <-time.After(3 * time.Second):
		wantPresent(t, e.versionDir("demo", "1.0.0"))
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("uninstall after the lock was released: %v", err)
	}
	wantGone(t, e.versionDir("demo", "1.0.0"))
}
