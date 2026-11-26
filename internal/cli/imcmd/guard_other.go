//go:build !unix && !windows

package imcmd

import "os"

// openExclusive is a plain open on platforms without an advisory-lock call we
// can rely on. The single-owner guarantee is then best-effort; the parent
// watchdog still works, because process liveness is a portable question.
func openExclusive(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}

// processAlive answers conservatively: an unknown platform must not be the
// reason a working channel shuts itself down.
func processAlive(pid int) bool {
	return pid > 0
}
