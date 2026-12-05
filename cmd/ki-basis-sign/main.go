// Command ki-basis-sign creates the release signing key pair and signs release manifests.
//
//	ki-basis-sign keygen               prints PRIVATE and PUBLIC key (base64); keep the private key secret
//	ki-basis-sign sign manifest.json   reads the private key from env UPDATE_SIGNING_KEY, writes manifest.json.sig
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "keygen":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		fmt.Println("PRIVATE (als Secret UPDATE_SIGNING_KEY speichern):", base64.StdEncoding.EncodeToString(priv.Seed()))
		fmt.Println("PUBLIC (per -ldflags in buildinfo.UpdateKey):", base64.StdEncoding.EncodeToString(pub))
		return nil
	case len(args) == 2 && args[0] == "sign":
		seed, err := base64.StdEncoding.DecodeString(os.Getenv("UPDATE_SIGNING_KEY"))
		if err != nil || len(seed) != ed25519.SeedSize {
			return errors.New("UPDATE_SIGNING_KEY fehlt oder ist ungültig")
		}
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), raw))
		return os.WriteFile(args[1]+".sig", []byte(sig+"\n"), 0o644)
	}
	return errors.New("erwartet: ki-basis-sign keygen | sign <datei>")
}
