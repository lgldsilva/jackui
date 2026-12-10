package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/lgldsilva/jackui/internal/vault"
)

// exportKey is `atrestctl export-key --mount NAME [--sealed B64]`: it unseals
// the mount's scope key with the master key and prints it, base64, on stdout,
// for escrow or for ATREST_SCOPE_KEY. The sealed key is the mount's
// atrest_scopes.key_sealed (base64), from --sealed, ATREST_SEALED_SCOPE_KEY or
// the first line of stdin; the master key comes ONLY from the environment
// (JACKUI_ATREST_MASTER_KEY), never a flag, so it stays out of shell history.
// No server and no database connection are needed.
func exportKey(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export-key", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mount := fs.String("mount", "", "mount name, exactly as configured (it is bound into the sealed key)")
	sealedFlag := fs.String("sealed", "", "sealed scope key, base64 (or ATREST_SEALED_SCOPE_KEY, or stdin)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *mount == "" {
		return errors.New("--mount is required")
	}
	mk, err := masterKeyFromEnv()
	if err != nil {
		return err
	}
	sealed, err := readSealed(*sealedFlag, stdin)
	if err != nil {
		return err
	}
	key, err := mk.OpenScopeKey(*mount, sealed)
	if err != nil {
		// Wrong master key, wrong mount name or a damaged value: the envelope
		// cannot tell them apart, and the error must not echo key material.
		return errors.New("cannot unseal the scope key: wrong master key, mount name or sealed value")
	}
	defer clear(key)
	_, err = fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(key))
	return err
}

// masterKeyFromEnv reads JACKUI_ATREST_MASTER_KEY (base64 of 32 bytes).
func masterKeyFromEnv() (vault.MasterKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("JACKUI_ATREST_MASTER_KEY")))
	if err != nil || len(raw) != vault.KeySize {
		return vault.MasterKey{}, errors.New("JACKUI_ATREST_MASTER_KEY must be set to base64 of exactly 32 bytes")
	}
	defer clear(raw)
	return vault.NewMasterKey(raw)
}

// readSealed decodes the sealed scope key from the flag, the environment or
// stdin. Whitespace is ignored anywhere: PostgreSQL's encode(…, 'base64')
// wraps lines every 76 characters, and a sealed scope key is longer.
func readSealed(flagValue string, stdin io.Reader) ([]byte, error) {
	raw := flagValue
	if strings.TrimSpace(raw) == "" {
		raw = os.Getenv("ATREST_SEALED_SCOPE_KEY")
	}
	if strings.TrimSpace(raw) == "" && stdin != nil {
		data, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			return nil, err
		}
		raw = string(data)
	}
	raw = strings.Join(strings.Fields(raw), "")
	if raw == "" {
		return nil, errors.New("the sealed scope key is required (--sealed, ATREST_SEALED_SCOPE_KEY or stdin)")
	}
	sealed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, errors.New("the sealed scope key must be base64")
	}
	return sealed, nil
}
