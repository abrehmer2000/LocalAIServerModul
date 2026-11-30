// Command pinengine writes internal/engine/manifest.json from an official
// llama.cpp release, using the SHA-256 digests GitHub computes for release
// files, so that no name or checksum is typed by hand.
//
// Run it from the installer directory:
//
//	go run ./tools/pinengine                  # newest numbered build release (bNNNN)
//	go run ./tools/pinengine -release b6500   # a specific release
//	go run ./tools/pinengine -check           # does the committed manifest still match GitHub?
//	go run ./tools/pinengine -list            # recent releases and their files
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

const releasesAPI = "https://api.github.com/repos/ggml-org/llama.cpp/releases"

func main() {
	release := flag.String("release", "", "llama.cpp release tag, e.g. b6500 (default: newest bNNNN release)")
	output := flag.String("output", filepath.Join("internal", "engine", "manifest.json"), "manifest to write or check")
	check := flag.Bool("check", false, "verify the manifest at -output against GitHub instead of writing it")
	list := flag.Bool("list", false, "print recent releases and their files instead of writing a manifest")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var err error
	switch {
	case *list:
		err = listReleases(ctx)
	case *check:
		err = checkManifest(ctx, *output)
	default:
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

// release is the part of GitHub's release object this tool uses.
type release struct {
	Tag        string  `json:"tag_name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []asset `json:"assets"`
}

// fetchRelease returns the tag and files of the named release, or of the
// newest numbered build when tag is empty. GitHub's "latest" release is not
// used: llama.cpp also publishes releases without builds. Prereleases are
// accepted because llama.cpp marks every numbered build as one.
func fetchRelease(ctx context.Context, tag string) (string, []asset, error) {
	if tag != "" {
		var r release
		if err := getJSON(ctx, releasesAPI+"/tags/"+tag, &r); err != nil {
			return "", nil, err
		}
		return r.Tag, r.Assets, nil
	}
	recent, err := recentReleases(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, r := range recent {
		if !r.Draft && engine.IsReleaseTag(r.Tag) {
			return r.Tag, r.Assets, nil
		}
	}
	return "", nil, fmt.Errorf("none of the %d most recent releases is a numbered build (bNNNN)", len(recent))
}

func recentReleases(ctx context.Context) ([]release, error) {
	var recent []release
	err := getJSON(ctx, releasesAPI+"?per_page=30", &recent)
	return recent, err
}

func listReleases(ctx context.Context) error {
	recent, err := recentReleases(ctx)
	if err != nil {
		return err
	}
	for i, r := range recent {
		fmt.Printf("%s draft=%t prerelease=%t files=%d\n", r.Tag, r.Draft, r.Prerelease, len(r.Assets))
		if i < 3 {
			for _, name := range names(r.Assets) {
				fmt.Printf("    %s\n", name)
			}
		}
	}
	return nil
}

func getJSON(ctx context.Context, endpoint string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", endpoint, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
