package imcmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/smallnest/pigo/internal/im"
)

// serveGuardInterval is how often the parent is checked. Two seconds is fast
// enough that a restarted app never sees a duplicate, and cheap enough to be
// invisible (one syscall per tick).
const serveGuardInterval = 2 * time.Second

// serveLock is the channel's single-owner lease.
//
// Two `pigo im serve` processes on one account are not a throughput problem,
// they are a correctness problem: each keeps its own message cursor, so the
// platform hands the same message to both and the user gets every reply twice.
// The stale one is worse than noisy — it may still be dialling a desktop
// endpoint that no longer exists, so half the replies are dial errors.
//
// The lease is an OS file lock (share-mode 0 on Windows, flock elsewhere), not a
// pid file: the kernel releases it when the holder dies, which is exactly the
// stale-lock case a pid file gets wrong.
type serveLock struct {
	path string
	file *os.File
}

// acquireServeLock takes the lease for one channel, or explains who holds it.
func acquireServeLock(channel string) (*serveLock, error) {
	path := serveLockPath(channel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("准备通道锁目录失败：%w", err)
	}
	f, err := openExclusive(path)
	if err != nil {
		return nil, fmt.Errorf("%s通道已经在运行%s。同时跑两个 pigo im serve 会让同一条消息被回复两次，"+
			"而且其中一个可能连着已经退出的桌面端；请先停掉它（桌面端设置页点「停止通道」）再启动",
			channelLabel(channel), describeHolder(path))
	}
	// We own it: rewrite the identity so a second instance's error names us.
	_ = f.Truncate(0)
	if _, err := f.Seek(0, io.SeekStart); err == nil {
		fmt.Fprintf(f, "pid=%d\nchannel=%s\nsince=%s\n",
			os.Getpid(), channel, time.Now().Format("2006-01-02 15:04:05"))
		_ = f.Sync()
	}
	return &serveLock{path: path, file: f}, nil
}

// Release drops the lease. Safe on a nil receiver, so callers can defer it
// unconditionally.
func (l *serveLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	// Closing the handle is what releases the lock; the file itself stays, so
	// the next holder inherits a readable identity rather than a fresh one.
	_ = l.file.Close()
	l.file = nil
}

// Path reports where the lease lives (for startup logs).
func (l *serveLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// serveLockPath puts the lease beside the bindings, so both live under the same
// $PIGO_HOME and a second channel (feishu, wechat) gets its own file.
func serveLockPath(channel string) string {
	base := filepath.Dir(im.DefaultBindingPath())
	return filepath.Join(base, "serve-"+channel+".lock")
}

// describeHolder renders "（pid 27144，2026-11-12 19:01:33 启动）" for the error,
// falling back to nothing when the file cannot be read.
func describeHolder(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return ""
	}
	var pid, since string
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "pid="):
			pid = strings.TrimSpace(strings.TrimPrefix(line, "pid="))
		case strings.HasPrefix(line, "since="):
			since = strings.TrimSpace(strings.TrimPrefix(line, "since="))
		}
	}
	switch {
	case pid != "" && since != "":
		return fmt.Sprintf("（pid %s，%s 启动）", pid, since)
	case pid != "":
		return fmt.Sprintf("（pid %s）", pid)
	default:
		return ""
	}
}

// channelLabel is the Chinese name used in operator-facing messages.
func channelLabel(channel string) string {
	if channel == channelWechat {
		return "微信"
	}
	return "飞书"
}

// watchParent cancels the returned context when pid exits.
//
// A channel started by the desktop app is useless once that app is gone: it has
// no sessions to drive, its control endpoint is dead, and it keeps stealing
// messages from the next channel the user starts. The app kills its child on a
// clean exit, but a crash, a force-quit or an update leaves it behind — which is
// precisely how a two-day-old process ends up answering half of every
// conversation. Tying the child's lifetime to the parent removes the guesswork
// from the app's own shutdown path.
func watchParent(ctx context.Context, pid int, logf func(string, ...any)) (context.Context, context.CancelFunc) {
	childCtx, cancel := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(serveGuardInterval)
		defer ticker.Stop()
		for {
			select {
			case <-childCtx.Done():
				return
			case <-ticker.C:
				if processAlive(pid) {
					continue
				}
				logf("父进程 %d 已退出，通道随之停止（不留一个没人看管的轮询进程）", pid)
				cancel()
				return
			}
		}
	}()
	return childCtx, cancel
}

// parseParentPID is a tiny helper for tests and callers that read the flag from
// a string.
func parseParentPID(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
