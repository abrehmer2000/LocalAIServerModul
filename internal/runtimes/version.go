// Package runtimes handles llama.cpp runtime archives and version checks.
package runtimes

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"syscall"
	"time"
)

// MinimumBuild is the oldest b-number build supporting the launch flags (--fit, -fa on, --kv-unified, --jinja,
// --metrics, --n-cpu-moe, /v1/messages). Any semantic version (>= 1.0.0) is newer than every b-number build.
const MinimumBuild = 8000

// MinimumDisplay is the German user-facing minimum.
const MinimumDisplay = "llama.cpp b8000 (bzw. Version 1.0.0 oder neuer)"

// ErrTooOld is returned by CheckBinary when the runtime is older than the minimum.
var ErrTooOld = errors.New("llama.cpp runtime too old: minimum b8000 (or version 1.0.0)")

var (
	llamaSemverRe = regexp.MustCompile(`version:\s*v?(\d+)\.(\d+)\.(\d+)`)
	llamaBuildRe  = regexp.MustCompile(`version:\s*b?(\d+)\b`)
)

// ParseVersion reads `llama-server --version` output such as "version: 1.1.0-dev (build 1, commit 779b413)" or
// "version: 7867 (abc1234)". Exactly one of build/semver is set; ok is false when no known form is found.
func ParseVersion(output string) (build int, semver [3]int, ok bool) {
	if m := llamaSemverRe.FindStringSubmatch(output); m != nil {
		for i := range semver {
			n, err := strconv.Atoi(m[i+1])
			if err != nil {
				return 0, [3]int{}, false
			}
			semver[i] = n
		}
		return 0, semver, true
	}
	if m := llamaBuildRe.FindStringSubmatch(output); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return 0, [3]int{}, false
		}
		return n, [3]int{}, true
	}
	return 0, [3]int{}, false
}

// MeetsMinimum reports whether a parsed version satisfies the minimum.
func MeetsMinimum(build int, semver [3]int) bool {
	if semver != ([3]int{}) {
		return semver[0] >= 1
	}
	return build >= MinimumBuild
}

// CheckBinary runs `<binary> --version`. An unparsable version is accepted (known=false, custom builds); the
// launch itself still reports engine_too_old when a flag is rejected. A too-old runtime yields ErrTooOld.
func CheckBinary(ctx context.Context, binary string, env []string) (known bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out []byte
	for attempt := 0; ; attempt++ {
		cmd := exec.CommandContext(ctx, binary, "--version")
		cmd.Env = env
		out, err = cmd.CombinedOutput() // llama-server prints the banner on stderr (older builds: stdout)
		// A just-written program can be "busy" while a parallel start still holds its write handle between fork and
		// exec (two slots preparing the same runtime); it clears within milliseconds, so ask again.
		if !errors.Is(err, syscall.ETXTBSY) || attempt >= 20 || ctx.Err() != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		return false, fmt.Errorf("engine --version failed: %w", err)
	}
	build, semver, ok := ParseVersion(string(out))
	if !ok {
		return false, nil
	}
	if !MeetsMinimum(build, semver) {
		return true, ErrTooOld
	}
	return true, nil
}
