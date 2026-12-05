// Package buildinfo holds values the release pipeline compiles in via -ldflags "-X ...".
package buildinfo

var (
	// Version is the release version without "v"; "dev" for local builds.
	Version = "dev"
	// UpdateKey is the base64 Ed25519 public key that signs release manifests. Empty disables the update check.
	UpdateKey = ""
	// UpdateURL is the default manifest URL (the signature lies next to it as <URL>.sig). Empty disables the check.
	UpdateURL = ""
)
