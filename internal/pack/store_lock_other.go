//go:build !unix

package pack

import "errors"

// LockStore has no store-wide lock on this platform, so it refuses, as
// UpdateRegistry does.
func LockStore() (func(), error) {
	return nil, errors.New("store lock is not supported on this platform")
}
