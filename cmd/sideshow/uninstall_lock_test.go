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

func TestUseHoldsTheStoreLockFromActivateThroughSync(t *testing.T) {
	e := syncedDemo(t)
	e.installSkillPack(t, "demo", "1.1.0")
	t.Setenv("HOME", e.home)
	t.Setenv("SIDESHOW_HOME", e.data)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.home, ".claude"))
	reached := false
	t.Cleanup(func() { afterActivate = func() {} })
	afterActivate = func() {
		reached = true
		f, err := os.OpenFile(filepath.Join(e.data, ".store.lock"), os.O_CREATE|os.O_RDONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			t.Errorf("the store was unlocked between activate and sync")
		}
	}
	if err := runUse([]string{"demo", "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if !reached {
		t.Errorf("use did not reach the point between activate and sync")
	}
}
