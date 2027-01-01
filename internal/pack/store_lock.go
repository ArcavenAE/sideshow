//go:build unix

package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// LockStore takes the store-wide lock, waiting for it. Install, use, sync,
// enable and uninstall hold it for their whole run, so none changes the store
// under another. The returned func releases it; so does exit. It is advisory
// and not reentrant, and is separate from the registry lock.
func LockStore() (func(), error) {
	if err := os.MkdirAll(SideshowDir(), 0o755); err != nil {
		return nil, fmt.Errorf("create sideshow dir: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(SideshowDir(), ".store.lock"), os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open store lock: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock store: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
