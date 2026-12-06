package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/management"
	"net/http"
	"regexp"
	"strings"
)

var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

// ValidModel reports whether m is well-formed and passes the download allowlist.
func ValidModel(m management.Model) bool {
	p, ok := Lookup(m.ID)
	if m.Hub {
		return validHubModel(m, p, ok)
	}
	if ok && p.Source == HubSource { // library entries are valid only with Hub set (a central and an agent may share a process)
		return false
	}
	if ok && p.Commit != "" && m.Commit != p.Commit {
		return false
	}
	if ok && p.SHA256 != "" && m.SHA256 != p.SHA256 {
		return false
	}
	if ok && p.Local && m.Repository != LocalRepository {
		return false
	}
	pinned := (commitPattern.MatchString(m.Commit) || m.Commit == LocalCommit(m.SHA256)) && hashPattern.MatchString(m.SHA256)
	return ok && m.Repository == p.Repository && fileAllowed(p, m.Filename) && pinned && m.Size > 0 && m.Size < 100<<30
}

// LocalCommit is the revision of a model pinned from a file on the agent rather than from Hugging Face.
func LocalCommit(sha256 string) string {
	if !hashPattern.MatchString(sha256) {
		return ""
	}
	return "local-" + sha256[:12]
}

// IsLocalCommit reports whether commit names an agent-supplied file; such a model is never downloaded.
func IsLocalCommit(commit string) bool { return strings.HasPrefix(commit, "local-") }

// fileAllowed accepts exactly the catalog filename, or, for entries whose file is
// discovered at resolve time, any plain model .gguf name in the allowlisted repository.
func fileAllowed(p Profile, name string) bool {
	if p.Filename != "" {
		return name == p.Filename
	}
	return modelFile(name)
}

// modelFile reports whether name is a plain .gguf model file (no path, not a projector).
func modelFile(name string) bool {
	return filePattern.MatchString(name) && !strings.Contains(strings.ToLower(name), "mmproj")
}

// DownloadURL returns the HTTPS URL from which m is fetched.
func DownloadURL(m management.Model) string { return fileURL(m, m.Filename) }

func fileURL(m management.Model, name string) string {
	return "https://huggingface.co/" + m.Repository + "/resolve/" + m.Commit + "/" + name
}

// ProjectorFor returns the pinned vision projector of m's catalog entry, if it has one.
func ProjectorFor(m management.Model) (Projector, bool) {
	p, ok := Lookup(m.ID)
	if !ok || p.MMProj == nil || p.Local || p.Repository != m.Repository || IsLocalCommit(m.Commit) {
		return Projector{}, false
	}
	return *p.MMProj, true
}

// ProjectorURL returns the HTTPS URL from which the projector of m is fetched.
func ProjectorURL(m management.Model, pr Projector) string { return fileURL(m, pr.Filename) }

// hubMeta is the part of the Hugging Face model API response that pinning needs.
type hubMeta struct {
	SHA      string `json:"sha"`
	Gated    any    `json:"gated"` // false, or "auto"/"manual" for repositories that need an accepted licence
	CardData struct {
		License any `json:"license"`
	} `json:"cardData"`
	Tags     []string `json:"tags"`
	Siblings []struct {
		Filename string `json:"rfilename"`
		Size     int64  `json:"size"`
		LFS      struct {
			SHA  string `json:"sha256"`
			Size int64  `json:"size"`
		} `json:"lfs"`
	} `json:"siblings"`
}

// fetchHubMeta loads and decodes the model metadata; failures map to fixed catalog error codes.
func fetchHubMeta(ctx context.Context, client *http.Client, url string) (hubMeta, error) {
	meta, _, err := getHubMeta(ctx, client, url)
	return meta, err
}

// getHubMeta is fetchHubMeta that also returns the HTTP status (0 when the host was not reached).
func getHubMeta(ctx context.Context, client *http.Client, url string) (meta hubMeta, status int, err error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := client.Do(req)
	if err != nil {
		return meta, 0, errors.New("catalog_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return meta, resp.StatusCode, errors.New("catalog_access_required")
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&meta) != nil {
		return meta, 200, errors.New("catalog_invalid")
	}
	return meta, 200, nil
}

// Resolve pins an approved catalog entry to its immutable upstream commit and LFS hash.
func Resolve(ctx context.Context, client *http.Client, alias string) (management.Model, error) {
	p, ok := Lookup(alias)
	if !ok {
		return management.Model{}, errors.New("model_not_in_catalog")
	}
	m := management.Model{ID: p.Alias, Repository: p.Repository, Filename: p.Filename, Embedding: p.Embedding}
	url := "https://huggingface.co/api/models/" + m.Repository + "?blobs=true"
	if p.Commit != "" {
		// Pinned: ask for exactly that revision, never the moving head.
		url = "https://huggingface.co/api/models/" + m.Repository + "/revision/" + p.Commit + "?blobs=true"
	}
	meta, err := fetchHubMeta(ctx, client, url)
	if err != nil {
		return m, err
	}
	if p.Commit != "" && meta.SHA != p.Commit {
		return management.Model{}, errors.New("catalog_pin_mismatch")
	}
	m.Commit = meta.SHA
	if m.Filename == "" {
		// Discovery: the repository must contain exactly one model file.
		for _, f := range meta.Siblings {
			if modelFile(f.Filename) {
				if m.Filename != "" {
					return management.Model{}, errors.New("catalog_ambiguous")
				}
				m.Filename = f.Filename
			}
		}
	}
	for _, f := range meta.Siblings {
		if f.Filename == m.Filename {
			m.SHA256 = f.LFS.SHA
			m.Size = f.Size
			if m.Size == 0 {
				m.Size = f.LFS.Size
			}
		}
	}
	if p.SHA256 != "" && m.SHA256 != p.SHA256 {
		return management.Model{}, errors.New("catalog_pin_mismatch")
	}
	if !ValidModel(m) {
		return m, errors.New("catalog_missing_integrity")
	}
	return m, nil
}
