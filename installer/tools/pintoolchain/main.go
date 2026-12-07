// Command pintoolchain rewrites bootstrap/toolchain.txt from the official Go
// release index, so that release names and checksums are never typed by hand.
//
// Run it from the installer directory:
//
//	go run ./tools/pintoolchain                    # newest stable release
//	go run ./tools/pintoolchain -version go1.27.4  # a specific release
//
// Review the resulting diff like any other change before committing it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const indexURL = "https://go.dev/dl/?mode=json&include=all"

func main() {
	version := flag.String("version", "", "Go release to pin, e.g. go1.27.4 (default: newest stable)")
	output := flag.String("output", filepath.Join("bootstrap", "toolchain.txt"), "lock file to write")
	flag.Parse()
	if err := run(*version, *output); err != nil {
		fmt.Fprintln(os.Stderr, "pintoolchain:", err)
		os.Exit(1)
	}
}

func run(version, output string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	releases, err := fetchIndex(ctx)
	if err != nil {
		return err
	}
	lock, err := lockFor(releases, version)
	if err != nil {
		return err
	}
	if err := writeAtomically(output, lock.Write); err != nil {
		return err
	}
	fmt.Printf("pinned %s in %s\n", lock.Version, output)
	return nil
}

func fetchIndex(ctx context.Context) ([]release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", indexURL, resp.Status)
	}
	var releases []release
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, fmt.Errorf("decoding release index: %w", err)
	}
	return releases, nil
}

// writeAtomically never leaves a half-written lock file behind.
func writeAtomically(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".toolchain-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := write(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp uses 0600; the lock is an ordinary, world-readable source file.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
