package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

// Minimum llama.cpp for the launch flags (--fit, -fa on, --kv-unified, --jinja, --metrics, --n-cpu-moe).
// This duplicates the small parser in cmd/ki-basis (parseLlamaVersion/meetsMinimum), which cannot be
// imported from here; keep both in sync. Releases with semantic versions (>= 1.0.0) are newer than every
// b-number build.
const minLlamaBuild = 8000

var (
	llamaSemverRe = regexp.MustCompile(`version:\s*v?(\d+)\.(\d+)\.(\d+)`)
	llamaBuildRe  = regexp.MustCompile(`version:\s*b?(\d+)\b`)
)

// parseEngineVersion reads `llama-server --version` output such as "version: 1.1.0-dev (build 1, commit 779b413)"
// or "version: 7867 (abc1234)". ok is false when no known form is found.
func parseEngineVersion(output string) (build int, semver [3]int, ok bool) {
	if m := llamaSemverRe.FindStringSubmatch(output); m != nil {
		for i := range semver {
			n, err := strconv.Atoi(m[i+1])
			if err != nil {
				return 0, semver, false
			}
			semver[i] = n
		}
		return 0, semver, true
	}
	if m := llamaBuildRe.FindStringSubmatch(output); m != nil {
		n, err := strconv.Atoi(m[1])
		return n, semver, err == nil
	}
	return 0, semver, false
}

func engineVersionOK(build int, semver [3]int) bool {
	if semver != ([3]int{}) {
		return semver[0] >= 1
	}
	return build >= minLlamaBuild
}

var errEngineTooOld = errors.New("llama.cpp runtime too old: minimum b8000 (or version 1.0.0)")

// checkEngineVersion runs `<binary> --version`. An unparsable version is accepted (custom builds); the launch
// itself still reports engine_too_old when a flag is rejected.
func checkEngineVersion(ctx context.Context, binary string) (known bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = RuntimeEnvironment(binary)
	out, err := cmd.CombinedOutput() // llama-server prints the banner on stderr (older builds: stdout)
	if err != nil {
		return false, fmt.Errorf("engine --version failed: %w", err)
	}
	build, semver, ok := parseEngineVersion(string(out))
	if !ok {
		return false, nil
	}
	if !engineVersionOK(build, semver) {
		return true, errEngineTooOld
	}
	return true, nil
}
