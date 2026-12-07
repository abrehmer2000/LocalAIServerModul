package engine

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// serverName is the engine program the core starts.
func serverName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

// assemble returns the directory holding llama-server from the first
// unpacked archive, after moving the files of further archives (such as
// the CUDA runtime) next to it and copying license files into it.
func assemble(unpacked []string) (string, error) {
	serverDir, err := findServer(unpacked[0])
	if err != nil {
		return "", err
	}
	for _, extra := range unpacked[1:] {
		if err := moveFilesInto(extra, serverDir); err != nil {
			return "", err
		}
	}
	if err := copyLicenses(unpacked[0], serverDir); err != nil {
		return "", err
	}
	// Some zip tools drop the executable bit; the engine must be runnable.
	return serverDir, os.Chmod(filepath.Join(serverDir, serverName()), 0o755)
}

// findServer returns the shallowest directory containing llama-server.
func findServer(root string) (string, error) {
	found, depth := "", -1
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != serverName() {
			return err
		}
		if level := strings.Count(path, string(filepath.Separator)); depth < 0 || level < depth {
			found, depth = filepath.Dir(path), level
		}
		return nil
	})
	if err == nil && found == "" {
		err = fmt.Errorf("archive contains no %s", serverName())
	}
	return found, err
}

// moveFilesInto flattens the files and links of src into dir. Existing
// files are never overwritten: two archives claiming the same file name
// indicate a packaging change that needs a human look.
func moveFilesInto(src, dir string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		target := filepath.Join(dir, d.Name())
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("%s exists in more than one archive", d.Name())
		}
		return os.Rename(path, target)
	})
}

// copyLicenses keeps license notices that sit outside the server directory.
func copyLicenses(root, dir string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(strings.ToUpper(e.Name()), "LICENSE") {
			continue
		}
		target := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(target); err == nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// versionTimeout bounds "llama-server --version", which loads all backends.
const versionTimeout = 60 * time.Second

// checkVersion starts the engine once. It proves that the build and its
// libraries load on this computer; it does not prove GPU acceleration,
// which the core can only see when a model runs.
func checkVersion(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, serverName()), "--version")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), libraryPath(dir)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w\n%s", serverName(), err, lastLines(string(out), 20))
	}
	return versionLine(string(out)), nil
}

// libraryPath lets the engine find the shared libraries shipped next to it,
// the same way the core sets it up when it starts the engine.
func libraryPath(dir string) []string {
	key := ""
	switch runtime.GOOS {
	case "linux":
		key = "LD_LIBRARY_PATH"
	case "darwin":
		key = "DYLD_LIBRARY_PATH"
	default:
		return nil // Windows searches the program's own directory
	}
	value := dir
	if existing := os.Getenv(key); existing != "" {
		value += string(os.PathListSeparator) + existing
	}
	return []string{key + "=" + value}
}

// versionLine picks the line naming the version, e.g. "version: 12858 (abc)".
func versionLine(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "version") {
			return strings.TrimSpace(line)
		}
	}
	return strings.TrimSpace(lines[0])
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
