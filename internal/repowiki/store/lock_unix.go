//go:build !windows

package store

import (
	"os"

	"golang.org/x/sys/unix"
)

// acquireLock takes an exclusive, non-blocking flock. The kernel drops the
// lock when the process dies, so a killed builder cannot wedge future builds
// (plan §2.2 / §7).
func acquireLock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func releaseLock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
