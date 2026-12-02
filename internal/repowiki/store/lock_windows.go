//go:build windows

package store

import (
	"os"

	"golang.org/x/sys/windows"
)

// acquireLock takes an exclusive, non-blocking byte-range lock on the .lock
// file. FAIL_IMMEDIATELY makes a second builder return build_in_progress
// instead of waiting; the kernel releases the lock automatically when the
// process is killed (taskkill /T /F), which is what makes strong-kill recovery
// work without an exit hook (plan §2.2 / §7).
func acquireLock(f *os.File) error {
	var ov windows.Overlapped
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &ov,
	)
}

func releaseLock(f *os.File) error {
	var ov windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}
