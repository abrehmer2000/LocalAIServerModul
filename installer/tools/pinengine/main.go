// Command pinengine writes internal/engine/manifest.json from an official
// llama.cpp release, using the SHA-256 digests GitHub computes for release
// files, so that no name or checksum is typed by hand.
//
// Run it from the installer directory:
//
//	go run ./tools/pinengine                  # newest release
//	go run ./tools/pinengine -release b6500   # a specific release
//	go run ./tools/pinengine -check           # does the committed manifest still match GitHub?
//
// Set GITHUB_TOKEN to avoid the API's rate limit for anonymous requests.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"localaiserver/installer/internal/engine"
)

const releasesAPI = "https://api.github.com/repos/ggml-org/llama.cpp/releases/"

func main() {
	release := flag.String("release", "", "llama.cpp release tag, e.g. b6500 (default: newest)")
	output := flag.String("output", filepath.Join("internal", "engine", "manifest.json"), "manifest to write or check")
	check := flag.Bool("check", false, "verify the manifest at -output against GitHub instead of writing it")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var err error
	if *check {
		err = checkManifest(ctx, *output)
	} else {
		err = writeManifest(ctx, *release, *output)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pinengine:", err)
		os.Exit(1)
	}
}

func writeManifest(ctx context.Context, release, output string) error {
	tag, assets, err := fetchRelease(ctx, release)
	if err != nil {
		return err
	}
	m, skipped, err := manifestFor(tag, assets)
	if err != nil {
		return err
	}
	data, err := encode(m)
	if err != nil {
		return err
	}
	if err := os.WriteFile(output, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("pinned llama.cpp %s with %d variants in %s\n", tag, len(m.Variants), output)
	for _, id := range skipped {
		fmt.Printf("  optional variant %s not in this release\n", id)
	}
	return nil
}

func checkManifest(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	committed, err := engine.Parse(data)
	if err != nil {
		return err
	}
	tag, assets, err := fetchRelease(ctx, committed.Release)
	if err != nil {
		return err
	}
	current, _, err := manifestFor(tag, assets)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(committed, current) {
		want, _ := encode(current)
		return fmt.Errorf("%s does not match release %s on GitHub; it would be:\n%s", path, tag, want)
	}
	fmt.Printf("%s matches llama.cpp %s on GitHub\n", path, tag)
	return nil
}

func encode(m engine.Manifest) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fetchRelease returns the tag and files of release, or of the newest
// release when release is empty.
func fetchRelease(ctx context.Context, release string) (string, []asset, error) {
	endpoint := releasesAPI + "latest"
	if release != "" {
		endpoint = releasesAPI + "tags/" + release
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("%s: %s", endpoint, resp.Status)
	}
	var body struct {
		Tag    string  `json:"tag_name"`
		Assets []asset `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", nil, err
	}
	return body.Tag, body.Assets, nil
}
