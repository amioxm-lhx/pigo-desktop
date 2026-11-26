package imcmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// deadPID is a pid no process can have, so processAlive has to say no. Using it
// instead of a killed child keeps the test from depending on process spawning.
const deadPID = 0x7FFF_FFF0

func TestServeLockRefusesASecondPoller(t *testing.T) {
	// The lock path lives under PIGO_HOME, so a temp home keeps the test off the
	// real one — and lets two acquisitions in one process exercise the OS lock
	// (a second handle, which is exactly what a second process would do).
	t.Setenv("PIGO_HOME", t.TempDir())

	first, err := acquireServeLock(channelWechat)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	// Released through t.Cleanup as well: a failure below must not leave the
	// handle open, or the temp-dir teardown cannot delete the file.
	t.Cleanup(first.Release)
	if first.Path() == "" {
		t.Fatal("lock has no path")
	}

	// Two pollers on one account are the bug this guards: same token, different
	// cursors, every message answered twice.
	if _, err := acquireServeLock(channelWechat); err == nil {
		t.Fatal("second acquire succeeded; two pollers would answer every message twice")
	} else {
		// The message has to name the holder, otherwise the operator has no way
		// to know which process to stop.
		if !strings.Contains(err.Error(), "已经在运行") {
			t.Fatalf("error does not explain the conflict: %v", err)
		}
		if !strings.Contains(err.Error(), "pid=") && !strings.Contains(err.Error(), "pid ") {
			t.Fatalf("error does not name the holder: %v", err)
		}
	}

	first.Release()
	again, err := acquireServeLock(channelWechat)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	again.Release()
}

func TestServeLockIsPerChannel(t *testing.T) {
	// Feishu and WeChat are independent bots on independent tokens; one must not
	// be blocked by the other's lease.
	t.Setenv("PIGO_HOME", t.TempDir())

	wechat, err := acquireServeLock(channelWechat)
	if err != nil {
		t.Fatalf("wechat acquire: %v", err)
	}
	defer wechat.Release()

	feishu, err := acquireServeLock(channelFeishu)
	if err != nil {
		t.Fatalf("feishu must not be blocked by the wechat lease: %v", err)
	}
	feishu.Release()

	if filepath.Base(wechat.Path()) == filepath.Base(serveLockPath(channelFeishu)) {
		t.Fatal("both channels share one lock file")
	}
}

func TestServeLockSurvivesAStaleFile(t *testing.T) {
	// A crashed holder leaves the file behind. The lease is the OS lock, not the
	// file, so a leftover file must not block the next start.
	t.Setenv("PIGO_HOME", t.TempDir())

	path := serveLockPath(channelWechat)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("pid=27144\nchannel=wechat\nsince=2026-11-12 19:01:33\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lock, err := acquireServeLock(channelWechat)
	if err != nil {
		t.Fatalf("a stale file must not block the lease: %v", err)
	}
	defer lock.Release()

	// Whoever takes the lease rewrites the identity, so the next loser of the
	// race is told about the current holder and not the dead one.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "27144") {
		t.Fatalf("stale identity kept: %s", raw)
	}
	if !strings.Contains(string(raw), "pid="+itoa(os.Getpid())) {
		t.Fatalf("lease does not name its holder: %s", raw)
	}
}

func TestWatchParentCancelsWhenTheParentDies(t *testing.T) {
	var logged string
	ctx, cancel := watchParent(context.Background(), deadPID, func(format string, a ...any) {
		logged = format
	})
	defer cancel()

	select {
	case <-ctx.Done():
	case <-time.After(serveGuardInterval * 4):
		t.Fatal("watcher did not stop the channel after its parent disappeared")
	}
	if logged == "" {
		t.Fatal("parent death was not logged")
	}
}

func TestWatchParentLeavesALiveParentAlone(t *testing.T) {
	// The channel this process runs must survive: a false positive here kills a
	// working bot.
	ctx, cancel := watchParent(context.Background(), os.Getpid(), func(string, ...any) {})
	defer cancel()

	select {
	case <-ctx.Done():
		t.Fatal("watcher cancelled while the parent was alive")
	case <-time.After(serveGuardInterval + 500*time.Millisecond):
	}
}

func TestParentPIDFlagParsing(t *testing.T) {
	cases := map[string]int{"": 0, "0": 0, "-3": 0, "abc": 0, "1234": 1234, " 99 ": 99}
	for raw, want := range cases {
		if got := parseParentPID(raw); got != want {
			t.Fatalf("parseParentPID(%q) = %d, want %d", raw, got, want)
		}
	}
}

// itoa avoids pulling strconv into a test that only needs one int.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
