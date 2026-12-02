// Command ki-basis runs the central, node agent and gateway from one binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"localaiserver/internal/apikey"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
	"os"
)

// admin-key is an explicit local operator action; existing application keys are never elevated.
func adminKeyCommand(args []string) error {
	flags := flag.NewFlagSet("admin-key", flag.ContinueOnError)
	path := flags.String("config", "config.local.json", "gateway configuration")
	out := flags.String("out", "", "new private credential JSON file (must not exist)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("--out required; new credentials are never printed")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	key, hash, err := apikey.New()
	if err != nil {
		return err
	}
	// The id reuses the first four random bytes (8 hex digits after the prefix).
	id := "admin-" + key[len(apikey.Prefix):len(apikey.Prefix)+8]
	if err = writeCredentialFile(*out, key, id); err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()
	rec := apikey.Record{ID: id, Owner: id, Admin: true, SHA256: hash}
	if err = st.CreateKey(context.Background(), rec, actor()); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "Administratorzugang gespeichert und sofort gültig. Zugangsdaten bleiben in der angegebenen privaten Datei.")
	return nil
}

// writeCredentialFile creates the private credential file; O_EXCL keeps an existing file from being overwritten.
func writeCredentialFile(path, key, id string) error {
	output, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer output.Close()
	if err = json.NewEncoder(output).Encode(map[string]string{"key": key, "id": id}); err != nil {
		return err
	}
	return output.Sync()
}
