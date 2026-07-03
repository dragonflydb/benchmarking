package infra

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Lock is an exclusive flock on a setup directory. It prevents concurrent
// dfbench processes from racing on state.json and the remote instances.
type Lock struct {
	f    *os.File
	path string
}

// AcquireLock takes a non-blocking exclusive flock on <setupDir>/.lock.
// It fails immediately if another process holds the lock.
func AcquireLock(setupDir string) (*Lock, error) {
	if err := os.MkdirAll(setupDir, 0o755); err != nil {
		return nil, fmt.Errorf("create setup dir: %w", err)
	}
	path := filepath.Join(setupDir, ".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("setup %q is already in use (lock: %s): another dfbench process holds the lock", filepath.Base(setupDir), path)
	}
	return &Lock{f: f, path: path}, nil
}

// Release unlocks and closes the lock file. The file is not deleted, since
// that would race with a process that has opened but not yet flocked it.
// Safe to call multiple times.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	unix.Flock(int(l.f.Fd()), unix.LOCK_UN)
	l.f.Close()
	l.f = nil
}
