//go:build windows

package imcmd

import (
	"os"
	"syscall"
)

// openExclusive opens path so that nobody else may open it for *writing*, which
// is Windows' way of taking a lock: a second channel asks for read+write and the
// share mode below refuses it, while the loser can still read the file to learn
// which pid holds the lease. The kernel drops the claim when the process exits.
//
// FILE_SHARE_READ rather than 0 is what makes that diagnostic possible: with no
// sharing at all, the process that lost the race cannot even read the holder's
// identity, and the error can only say "already running" without a pid.
func openExclusive(path string) (*os.File, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(
		ptr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ, // readers welcome, writers refused
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

// processAlive reports whether pid is running right now.
//
// GetExitCodeProcess is the check that works without holding any rights beyond
// query: OpenProcess fails outright for a pid that no longer exists, and a pid
// that exists but has exited reports a code other than STILL_ACTIVE.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const processQueryLimitedInformation = 0x1000
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(handle)
	var code uint32
	if err := syscall.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}
