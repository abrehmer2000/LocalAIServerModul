package main

import (
	"strings"
	"testing"

	"localaiserver/installer/internal/engine"
)

func fakeAsset(name string) asset {
	return asset{
		Name:   name,
		Size:   100,
		Digest: "sha256:" + strings.Repeat("b", 64),
		URL:    engine.ReleaseBase + "b6500/" + name,
	}
}

func requiredAssets() []asset {
	var assets []asset
	for _, name := range []string{
		"llama-b6500-bin-macos-arm64.zip",
		"llama-b6500-bin-macos-x64.zip",
		"llama-b6500-bin-ubuntu-x64.zip",
		"llama-b6500-bin-win-cpu-x64.zip",
		"llama-b6500-xcframework.zip", // unrelated files are ignored
	} {
		assets = append(assets, fakeAsset(name))
	}
	return assets
}

func variantIDs(m engine.Manifest) map[string]engine.Variant {
	out := map[string]engine.Variant{}
	for _, v := range m.Variants {
		out[v.ID] = v
	}
	return out
}

func TestManifestForRequiredBuildsOnly(t *testing.T) {
	m, skipped, err := manifestFor("b6500", requiredAssets())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Variants) != 4 || len(skipped) != 4 {
		t.Fatalf("variants %v, skipped %v", variantIDs(m), skipped)
	}
}

func TestManifestForPairsNewestCUDA12BuildWithItsRuntime(t *testing.T) {
	assets := append(requiredAssets(),
		fakeAsset("llama-b6500-bin-win-cuda-12.4-x64.zip"),
		fakeAsset("cudart-llama-bin-win-cuda-12.4-x64.zip"),
		fakeAsset("llama-b6500-bin-win-cuda-12.8-x64.zip"), // no matching runtime
		fakeAsset("llama-b6500-bin-win-cuda-13.1-x64.zip"),
		fakeAsset("cudart-llama-bin-win-cuda-13.1-x64.zip"),
	)
	m, _, err := manifestFor("b6500", assets)
	if err != nil {
		t.Fatal(err)
	}
	cuda, ok := variantIDs(m)["windows-x64-cuda"]
	if !ok || len(cuda.Archives) != 2 {
		t.Fatalf("cuda variant %+v", cuda)
	}
	if !strings.HasSuffix(cuda.Archives[0].URL, "win-cuda-12.4-x64.zip") || !strings.HasSuffix(cuda.Archives[1].URL, "cudart-llama-bin-win-cuda-12.4-x64.zip") {
		t.Fatalf("picked %s + %s", cuda.Archives[0].URL, cuda.Archives[1].URL)
	}
}

func TestManifestForAcceptsTarGzArchives(t *testing.T) {
	assets := requiredAssets()
	assets[0] = fakeAsset("llama-b6500-bin-macos-arm64.tar.gz")
	if _, _, err := manifestFor("b6500", assets); err != nil {
		t.Fatal(err)
	}
}

func TestManifestForListsFilesWhenARequiredBuildIsMissing(t *testing.T) {
	_, _, err := manifestFor("b6500", requiredAssets()[1:])
	if err == nil || !strings.Contains(err.Error(), "macos-arm64-metal") || !strings.Contains(err.Error(), "llama-b6500-bin-ubuntu-x64.zip") {
		t.Fatalf("error %v should name the variant and list the release files", err)
	}
}

func TestManifestForRequiresGitHubDigest(t *testing.T) {
	assets := requiredAssets()
	assets[0].Digest = ""
	if _, _, err := manifestFor("b6500", assets); err == nil {
		t.Fatal("asset without digest accepted")
	}
}
