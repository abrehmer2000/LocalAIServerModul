package central

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	packagedAgentDir  = "/var/lib/ki-basis/agent"
	packagedAgentUnit = "ki-basis-agent.service"
	macAgentDir       = "/Library/Application Support/KI-Basis/Agent"
	macCentralLabel   = "de.ki-basis.zentrale"
	systemctlTimeout  = 30 * time.Second
)

// agentDirCandidates lists where an agent keeps its state; KI_AGENT_DIR overrides the defaults.
func agentDirCandidates() []string {
	if dir := os.Getenv(agentDirEnv); dir != "" {
		return []string{dir}
	}
	user, _ := os.UserConfigDir()
	return orderAgentDirs(runtime.GOOS, user, packagedService())
}

// orderAgentDirs puts the service agent first when the Zentrale itself runs as a packaged service.
func orderAgentDirs(goos, userConfig string, packaged bool) []string {
	var dirs []string
	if userConfig != "" {
		dirs = append(dirs, filepath.Join(userConfig, "KI-Basis", "agent"))
	}
	switch goos {
	case "windows":
		if packaged {
			return append([]string{windowsAgentDir()}, dirs...)
		}
	case "linux":
		if packaged {
			return append([]string{packagedAgentDir}, dirs...)
		}
		dirs = append(dirs, packagedAgentDir)
	case "darwin":
		if packaged {
			return append([]string{macAgentDir}, dirs...)
		}
		dirs = append(dirs, macAgentDir)
	}
	return dirs
}

// windowsAgentDir is the data folder of the MSI's agent service.
func windowsAgentDir() string {
	base := strings.TrimRight(os.Getenv("ProgramData"), `\`)
	if base == "" {
		base = `C:\ProgramData`
	}
	return base + `\KI-Basis\Agent`
}

// packagedService reports whether the agent is a separate installed service (systemd unit, Windows service or the
// pkg's LaunchDaemon; launchd names the daemon it started in XPC_SERVICE_NAME, and there HOME is /var/empty).
func packagedService() bool {
	if runtime.GOOS == "windows" {
		return windowsAgentServiceExists()
	}
	if runtime.GOOS == "darwin" {
		return os.Getenv("XPC_SERVICE_NAME") == macCentralLabel
	}
	if runtime.GOOS != "linux" || os.Getenv("INVOCATION_ID") == "" {
		return false
	}
	for _, dir := range []string{"/lib/systemd/system", "/usr/lib/systemd/system", "/etc/systemd/system"} {
		if _, err := os.Stat(filepath.Join(dir, packagedAgentUnit)); err == nil {
			return true
		}
	}
	return false
}

// spawnAgent starts the agent of this host: the installed service if there is one, else a detached child.
// The service account may not start a system LaunchDaemon on macOS, so there it is always the child; the daemon
// itself is already waiting from the pkg's postinstall (find() sees it first) unless autostart switched it off.
func spawnAgent(dir string) error {
	if os.Getenv(agentDirEnv) == "" && runtime.GOOS != "darwin" && packagedService() {
		return startPackagedAgent()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The default directory under /var/empty is not writable for the service account, so macOS always passes --dir.
	cmd := agentCommand(exe, dir, os.Getenv(agentDirEnv) != "" || runtime.GOOS == "darwin")
	if err = cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// agentCommand builds the agent child in its own session so it outlives the Zentrale and its service group.
func agentCommand(exe, dir string, explicitDir bool) *exec.Cmd {
	args := []string{"agent-ui", "--open-browser=false", "--quiet-setup"}
	if explicitDir {
		args = append(args, "--dir", dir)
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = detachedProcAttr()
	return cmd
}

// startPackagedAgent asks systemd (polkit rule for user ki-basis) to start the agent unit in its own cgroup.
func startPackagedAgent() error {
	if runtime.GOOS == "windows" {
		return startWindowsAgentService()
	}
	ctx, cancel := context.WithTimeout(context.Background(), systemctlTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "start", packagedAgentUnit).Run()
}
