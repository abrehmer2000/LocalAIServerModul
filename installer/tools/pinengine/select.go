package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"localaiserver/installer/internal/engine"
	"localaiserver/installer/internal/platform"
)

// asset is one file of a GitHub release.
type asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // "sha256:<hex>", computed by GitHub
	URL    string `json:"browser_download_url"`
}

// rule maps release files to one engine variant.
type rule struct {
	id          string
	platform    platform.Platform
	accelerator engine.Accelerator
	optional    bool // older or newer releases may lack this build
	pick        func([]asset) ([]asset, bool)
}

// rules lists the builds the installer offers. The first file of a variant
// contains llama-server. Names follow llama.cpp's release workflow, e.g.
// llama-b12858-bin-macos-arm64.tar.gz or llama-b12858-bin-win-cpu-x64.zip.
var rules = []rule{
	{id: "macos-arm64-metal", platform: platform.DarwinARM64, accelerator: engine.Metal, pick: single(`macos-arm64`)},
	{id: "macos-x64-cpu", platform: platform.DarwinAMD64, accelerator: engine.CPU, pick: single(`macos-x64`)},
	{id: "linux-x64-cpu", platform: platform.LinuxAMD64, accelerator: engine.CPU, pick: single(`ubuntu-x64`)},
	{id: "linux-x64-cuda", platform: platform.LinuxAMD64, accelerator: engine.CUDA, optional: true, pick: cuda12("ubuntu")},
	{id: "linux-x64-vulkan", platform: platform.LinuxAMD64, accelerator: engine.Vulkan, optional: true, pick: single(`ubuntu-vulkan-x64`)},
	{id: "linux-arm64-cpu", platform: platform.LinuxARM64, accelerator: engine.CPU, optional: true, pick: single(`ubuntu-arm64`)},
	{id: "linux-arm64-vulkan", platform: platform.LinuxARM64, accelerator: engine.Vulkan, optional: true, pick: single(`ubuntu-vulkan-arm64`)},
	{id: "windows-x64-cpu", platform: platform.WindowsAMD64, accelerator: engine.CPU, pick: single(`win-cpu-x64`)},
	{id: "windows-x64-cuda", platform: platform.WindowsAMD64, accelerator: engine.CUDA, optional: true, pick: cuda12("win")},
	{id: "windows-arm64-cpu", platform: platform.WindowsARM64, accelerator: engine.CPU, optional: true, pick: single(`win-cpu-arm64`)},
}

// single matches exactly one "llama-b<N>-bin-<suffix>" archive.
func single(suffix string) func([]asset) ([]asset, bool) {
	pattern := regexp.MustCompile(`^llama-b[0-9]+-bin-` + regexp.QuoteMeta(suffix) + `\.(zip|tar\.gz)$`)
	return func(assets []asset) ([]asset, bool) {
		var found []asset
		for _, a := range assets {
			if pattern.MatchString(a.Name) {
				found = append(found, a)
			}
		}
		return found, len(found) == 1
	}
}

// cuda12 picks the newest x64 CUDA 12 build for system ("win" or "ubuntu")
// together with the CUDA runtime archive of the same version. CUDA 12 runs
// on drivers since 2022 and on older GPUs that CUDA 13 no longer supports.
// Runtime archives are named "cudart-llama-bin-win-cuda-12.4-x64.zip" or
// "cudart-llama-b12858-bin-ubuntu-cuda-12.8-x64.tar.gz".
func cuda12(system string) func([]asset) ([]asset, bool) {
	suffix := `-bin-` + regexp.QuoteMeta(system) + `-cuda-12\.([0-9]+)-x64\.(?:zip|tar\.gz)$`
	build := regexp.MustCompile(`^llama-b[0-9]+` + suffix)
	cudaRuntime := regexp.MustCompile(`^cudart-llama(?:-b[0-9]+)?` + suffix)
	return func(assets []asset) ([]asset, bool) {
		builds, runtimes := map[int]asset{}, map[int]asset{}
		for _, a := range assets {
			if m := build.FindStringSubmatch(a.Name); m != nil {
				minor, _ := strconv.Atoi(m[1])
				builds[minor] = a
			}
			if m := cudaRuntime.FindStringSubmatch(a.Name); m != nil {
				minor, _ := strconv.Atoi(m[1])
				runtimes[minor] = a
			}
		}
		var minors []int
		for minor := range builds {
			if _, ok := runtimes[minor]; ok {
				minors = append(minors, minor)
			}
		}
		if len(minors) == 0 {
			return nil, false
		}
		newest := slices.Max(minors)
		return []asset{builds[newest], runtimes[newest]}, true
	}
}

// manifestFor applies rules to the assets of release.
func manifestFor(release string, assets []asset) (engine.Manifest, []string, error) {
	m := engine.Manifest{Release: release, License: "MIT"}
	var skipped []string
	for _, r := range rules {
		picked, ok := r.pick(assets)
		if !ok {
			if r.optional {
				skipped = append(skipped, r.id)
				continue
			}
			return engine.Manifest{}, nil, fmt.Errorf("%s: no unique archive for %s; release files:\n  %s",
				release, r.id, strings.Join(names(assets), "\n  "))
		}
		v := engine.Variant{ID: r.id, Platform: r.platform.String(), Accelerator: r.accelerator}
		for _, a := range picked {
			archive, err := toArchive(a)
			if err != nil {
				return engine.Manifest{}, nil, err
			}
			v.Archives = append(v.Archives, archive)
		}
		m.Variants = append(m.Variants, v)
	}
	return m, skipped, m.Validate()
}

func toArchive(a asset) (engine.Archive, error) {
	checksum, ok := strings.CutPrefix(a.Digest, "sha256:")
	if !ok {
		return engine.Archive{}, fmt.Errorf("%s: GitHub reports no SHA-256 digest", a.Name)
	}
	return engine.Archive{URL: a.URL, SHA256: checksum, Size: a.Size}, nil
}

func names(assets []asset) []string {
	out := make([]string, len(assets))
	for i, a := range assets {
		out[i] = a.Name
	}
	slices.Sort(out)
	return out
}
