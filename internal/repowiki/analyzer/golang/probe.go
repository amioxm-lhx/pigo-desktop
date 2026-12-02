package golang

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ProbeResult records toolchain detection. P0 still runs the probe (it drives
// the degraded/overview markers) but never enters the exact branch, so a
// missing or too-old Go toolchain cannot fail a build (plan §3.1, §12).
type ProbeResult struct {
	Available bool   `json:"available"`
	GoVersion string `json:"goVersion"`
	Declared  string `json:"declared"`
	Reason    string `json:"reason"`
}

var majorMinor = regexp.MustCompile(`(\d+)\.(\d+)`)

// Probe compares the local Go major.minor with the go.mod go/toolchain
// directive. Pre-release strings like "1.27rc1" are compared only on
// major.minor, never as raw strings (plan §3.1).
func Probe(root string) ProbeResult {
	res := ProbeResult{}
	goBin, err := exec.LookPath("go")
	if err != nil {
		res.Reason = "go_toolchain_missing"
		return res
	}
	declared := readDirective(filepath.Join(root, "go.mod"))
	res.Declared = declared

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, goBin, "env", "GOVERSION")
	cmd.Dir = root
	// Never let Go silently download a whole toolchain (plan §3.1).
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	out, err := cmd.Output()
	if err != nil {
		res.Reason = "go_env_failed"
		return res
	}
	res.GoVersion = strings.TrimSpace(string(out))

	if declared != "" && olderThan(res.GoVersion, declared) {
		res.Reason = "go_version_too_old"
		return res
	}
	res.Available = true
	return res
}

func readDirective(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "go ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "go "))
		}
		if strings.HasPrefix(line, "toolchain ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "toolchain "))
		}
	}
	return ""
}

// olderThan compares only major.minor. A declared "1.27rc1" parses as 1.27,
// so it no longer sorts unpredictably against "1.27".
func olderThan(have, declared string) bool {
	hm, hd := majorMinor.FindStringSubmatch(have), majorMinor.FindStringSubmatch(declared)
	if len(hm) < 3 || len(hd) < 3 {
		return false // unparseable: treat as satisfied, build degrades elsewhere
	}
	a, _ := strconv.Atoi(hm[1])
	b, _ := strconv.Atoi(hm[2])
	c, _ := strconv.Atoi(hd[1])
	d, _ := strconv.Atoi(hd[2])
	return a < c || (a == c && b < d)
}
