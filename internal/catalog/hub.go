package catalog

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"localaiserver/internal/config"
	"localaiserver/internal/management"
)

// HubSource marks catalog entries of the open library: GGUF files from Hugging Face that an operator approved
// by their SHA-256 in the dashboard. Such entries are not tested by KI-Basis and have no vision projector.
const HubSource = "huggingface"

// HubBase is the Hugging Face origin used to resolve library references.
const HubBase = "https://huggingface.co"

var (
	quantPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
	shardPattern   = regexp.MustCompile(`-\d{5}-of-\d{5}\.gguf$`)
	fileQuantMatch = regexp.MustCompile(`(?i)(?:^|[-._])((?:UD-)?(?:IQ|Q)\d[A-Za-z0-9_]*|BF16|F16|F32)$`)
	aliasUnsafe    = regexp.MustCompile(`[^a-z0-9._-]+`)
	licensePattern = regexp.MustCompile(`^[A-Za-z0-9._:+ -]{1,100}$`)
)

// LicenseUnknown is the licence of a library model whose repository names none; approving it needs explicit confirmation.
const LicenseUnknown = "unbekannt"

// HubRef is a parsed library reference: a repository plus a quantization or an exact file name.
type HubRef struct {
	Repo  string
	Quant string // "" = any model file of the repository
	File  string // "" = chosen by Quant
}

// HubAmbiguousError lists the files that matched a reference more than once, so the operator can name one.
type HubAmbiguousError struct{ Files []string }

func (e *HubAmbiguousError) Error() string { return "hub_ambiguous" }

// ParseHubRef accepts "hf.co/<owner>/<repo>[:<quant>]" (also huggingface.co/, with or without https://) or
// "<owner>/<repo>[:<quant>]", plus an optional exact file name.
func ParseHubRef(ref, file string) (HubRef, error) {
	ref = strings.TrimSpace(ref)
	for _, prefix := range []string{"https://", "http://", "hf.co/", "huggingface.co/"} {
		ref = strings.TrimPrefix(ref, prefix)
	}
	repo, quant, hasQuant := strings.Cut(ref, ":")
	r := HubRef{Repo: repo, Quant: quant, File: strings.TrimSpace(file)}
	if !repoPattern.MatchString(repo) || strings.Contains(repo, "..") || strings.HasPrefix(repo, ".") || strings.Contains(repo, "/.") ||
		hasQuant && (!quantPattern.MatchString(quant) || strings.Contains(quant, "..")) ||
		r.File != "" && !modelFile(r.File) {
		return r, errors.New("hub_ref_invalid")
	}
	return r, nil
}

// hubFileQuant returns the quantization named in a file name ("model-Q4_K_M.gguf" -> "Q4_K_M"), or "".
func hubFileQuant(file string) string {
	m := fileQuantMatch.FindStringSubmatch(strings.TrimSuffix(file, ".gguf"))
	if m == nil {
		return ""
	}
	return m[1]
}

// HubAlias is the model alias of a repository and quantization, e.g. "gemma-3-4b-it-gguf-q4_k_m". It is derived, so a
// client's "hf.co/<repo>:<quant>" finds the approved entry without a lookup table.
func HubAlias(repo, quant string) string {
	_, short, _ := strings.Cut(repo, "/")
	name := strings.Trim(aliasUnsafe.ReplaceAllString(strings.ToLower(short+"-"+quant), "-"), "-._")
	if len(name) > 120 {
		name = strings.Trim(name[:120], "-._")
	}
	return name
}

// HubAliasOf is HubAlias for a reference string; ok is false when it is not a Hugging Face reference with a quantization.
func HubAliasOf(ref string) (alias string, ok bool) {
	if !strings.HasPrefix(ref, "hf.co/") && !strings.HasPrefix(ref, "huggingface.co/") {
		return "", false
	}
	r, err := ParseHubRef(ref, "")
	if err != nil || r.Quant == "" {
		return "", false
	}
	return HubAlias(r.Repo, r.Quant), true
}

// matchesQuant reports whether file names the quantization q as a whole token ("Q4_K" does not match "Q4_K_M").
func matchesQuant(file, q string) bool {
	name, q := strings.ToLower(strings.TrimSuffix(file, ".gguf")), strings.ToLower(q)
	for from := 0; ; {
		i := strings.Index(name[from:], q)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(q)
		if (i == 0 || strings.ContainsRune("-._", rune(name[i-1]))) && (end == len(name) || strings.ContainsRune("-.", rune(name[end]))) {
			return true
		}
		from = i + 1
	}
}

// HubCandidate is what the operator reviews before approving a library model.
type HubCandidate struct {
	Profile Profile          `json:"profile"`
	Model   management.Model `json:"model"`
}

// ResolveHub looks the reference up at base (the Hugging Face origin) and pins file, size, commit and SHA-256 from
// the repository's LFS pointer. commit "" resolves the current head; a commit resolves exactly that revision.
func ResolveHub(ctx context.Context, client *http.Client, base string, ref HubRef, commit string) (HubCandidate, error) {
	api := base + "/api/models/" + ref.Repo
	if commit != "" {
		if !commitPattern.MatchString(commit) {
			return HubCandidate{}, errors.New("hub_ref_invalid")
		}
		api += "/revision/" + url.PathEscape(commit)
	}
	meta, status, err := getHubMeta(ctx, client, api+"?blobs=true")
	switch {
	case status == http.StatusNotFound:
		return HubCandidate{}, errors.New("hub_not_found")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return HubCandidate{}, errors.New("hub_private") // Hugging Face answers 401 for private and for unknown repositories
	case err != nil:
		return HubCandidate{}, err
	case meta.Gated != nil && meta.Gated != false:
		return HubCandidate{}, errors.New("hub_gated")
	case !commitPattern.MatchString(meta.SHA) || commit != "" && meta.SHA != commit:
		return HubCandidate{}, errors.New("catalog_invalid")
	}
	var names []string
	for _, f := range meta.Siblings {
		if modelFile(f.Filename) && !shardPattern.MatchString(f.Filename) && hubSelected(ref, f.Filename) {
			names = append(names, f.Filename)
		}
	}
	if ref.Quant == "" && ref.File == "" {
		names = preferDefaultQuant(names)
	}
	switch {
	case len(names) == 0:
		return HubCandidate{}, errors.New("hub_no_match")
	case len(names) > 1:
		slices.Sort(names)
		return HubCandidate{}, &HubAmbiguousError{Files: names}
	}
	return hubCandidate(ref, meta, names[0])
}

// defaultQuant is what Ollama pulls for a reference without ":<quant>" when the repository has it.
const defaultQuant = "Q4_K_M"

// preferDefaultQuant narrows several files to those of the default quantization, if there are any.
func preferDefaultQuant(names []string) []string {
	if len(names) < 2 {
		return names
	}
	if q := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !matchesQuant(n, defaultQuant) }); len(q) > 0 {
		return q
	}
	return names
}

// hubSelected reports whether file is a candidate for ref: an exact name, else the quantization token, else any file.
func hubSelected(ref HubRef, file string) bool {
	switch {
	case ref.File != "":
		return file == ref.File
	case ref.Quant != "":
		return matchesQuant(file, ref.Quant)
	}
	return true
}

func hubCandidate(ref HubRef, meta hubMeta, file string) (HubCandidate, error) {
	m := management.Model{Repository: ref.Repo, Filename: file, Commit: meta.SHA, Hub: true}
	for _, f := range meta.Siblings {
		if f.Filename == file {
			m.SHA256, m.Size = f.LFS.SHA, f.Size
			if m.Size == 0 {
				m.Size = f.LFS.Size
			}
		}
	}
	// The quantization comes from the file: a named quant that the chosen file does not carry would label the wrong model.
	quant := ref.Quant
	switch {
	case quant != "" && !matchesQuant(file, quant):
		return HubCandidate{}, errors.New("hub_quant_mismatch")
	case quant == "":
		quant = hubFileQuant(file)
	}
	if quant == "" {
		quant = strings.TrimSuffix(file, ".gguf")
	}
	m.ID = HubAlias(ref.Repo, quant)
	_, short, _ := strings.Cut(ref.Repo, "/")
	p := Profile{
		Name: truncate(short+" "+quant, 100), Alias: m.ID, Class: ClassStandard, Repository: ref.Repo, Filename: file,
		Quantization: quant + " · GGUF", Source: HubSource, License: hubLicense(meta), Commit: m.Commit, SHA256: m.SHA256,
		MinRAMBytes: uint64(max(m.Size, 0)) + 4*gib, // file size plus headroom, like the built-in entries
	}
	// A file without LFS hash (or an alias that is not a valid ID) is never offered for approval.
	if !validHubModel(m, Profile{}, false) || validProfile(p) != nil {
		return HubCandidate{}, errors.New("hub_missing_integrity")
	}
	return HubCandidate{Profile: p, Model: m}, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// hubLicense reads the licence from the model card, else from a "license:" tag; unknown stays visibly unknown.
func hubLicense(meta hubMeta) string {
	if s, ok := meta.CardData.License.(string); ok && licensePattern.MatchString(s) {
		return s
	}
	for _, t := range meta.Tags {
		if l, ok := strings.CutPrefix(t, "license:"); ok && licensePattern.MatchString(l) {
			return l
		}
	}
	return LicenseUnknown
}

// validHubModel checks a library model. p/ok is the local catalog entry, if any: it must be the same artifact.
func validHubModel(m management.Model, p Profile, ok bool) bool {
	if ok && (p.Source != HubSource || p.Repository != m.Repository || p.Filename != m.Filename ||
		p.Commit != m.Commit || p.SHA256 != m.SHA256) {
		return false
	}
	return config.ValidID(m.ID) && !m.Embedding && repoPattern.MatchString(m.Repository) && !strings.Contains(m.Repository, "..") &&
		modelFile(m.Filename) && commitPattern.MatchString(m.Commit) && hashPattern.MatchString(m.SHA256) &&
		m.Size > 0 && m.Size < 100<<30
}

// AddHub adds an approved entry to the catalog; adding the identical entry again is a no-op. An alias used by another
// entry is refused with hub_alias_taken.
func AddHub(p Profile) error {
	mu.Lock()
	defer mu.Unlock()
	exists, err := checkHub(p)
	if err == nil && !exists {
		hub = append(hub, p)
	}
	return err
}

// CheckHub is AddHub without adding: exists reports that the identical entry is already in the library.
func CheckHub(p Profile) (exists bool, err error) {
	mu.RLock()
	defer mu.RUnlock()
	return checkHub(p)
}

func checkHub(p Profile) (bool, error) {
	if p.Source != HubSource || p.Commit == "" || p.SHA256 == "" || validProfile(p) != nil {
		return false, errors.New("hub_missing_integrity")
	}
	for _, q := range slices.Concat(builtin, local, hub) {
		if q.Alias != p.Alias {
			continue
		}
		if q.Source == HubSource && q.Repository == p.Repository && q.Filename == p.Filename && q.SHA256 == p.SHA256 {
			return true, nil
		}
		return false, errors.New("hub_alias_taken")
	}
	return false, nil
}

// RemoveHub deletes an open-library entry from the catalog; it reports whether the alias was one.
func RemoveHub(alias string) bool {
	mu.Lock()
	defer mu.Unlock()
	n := len(hub)
	hub = slices.DeleteFunc(hub, func(p Profile) bool { return p.Alias == alias })
	return len(hub) != n
}

// SetHub replaces the open-library entries (the control plane restores them from its database at start).
// It returns the aliases it could not take over (alias taken by a built-in entry, or incomplete).
func SetHub(in []Profile) (skipped []string) {
	mu.Lock()
	defer mu.Unlock()
	hub = nil
	for _, p := range in {
		exists, err := checkHub(p)
		switch {
		case err != nil:
			skipped = append(skipped, p.Alias)
		case !exists:
			hub = append(hub, p)
		}
	}
	return skipped
}
