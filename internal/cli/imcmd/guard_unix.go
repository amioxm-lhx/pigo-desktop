//go:build unix

package imcmd

import (
	"os"
	"syscall"
)

// openExclusive takes an exclusive advisory lock on path. The lock is tied to
// the open file description, so it disappears with the process — no stale lease
// to clean up after a crash.
func openExclusive(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// processAlive reports whether pid is running right now. Signal 0 performs the
// permission and existence check without delivering anything.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
