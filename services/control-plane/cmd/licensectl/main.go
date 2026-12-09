// Command licensectl creates Ed25519 entitlement keys and signs entitlements for a tenant.
//
//	licensectl keygen -id prod-2026 -out ./keys          # writes prod-2026.key (0600) and prints the public key
//	licensectl sign -key ./keys/prod-2026.key -id prod-2026 -tenant <uuid> -plan team -devices 50 -runs 10 -workers 5 -days 365
//
// The control plane trusts public keys listed in ENTITLEMENT_PUBLIC_KEYS="id:base64,...".
// Keep private keys offline; never commit them.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/piyasak/androidservice/services/control-plane/internal/entitlement"
)

var reID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
var reUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: licensectl keygen -id <key-id> -out <dir> | sign -key <file> -id <key-id> -tenant <uuid> [-plan team] [-devices N] [-runs N] [-workers N] [-days N]")
	os.Exit(2)
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	id := fs.String("id", "", "key id")
	out := fs.String("out", ".", "output directory")
	_ = fs.Parse(args)
	if !reID.MatchString(*id) {
		return errors.New("-id must be 1-64 chars [a-zA-Z0-9_.-]")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	path := filepath.Join(*out, *id+".key")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists; refusing to overwrite", path)
	}
	if err := os.MkdirAll(*out, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Printf("private key: %s (keep offline)\nENTITLEMENT_PUBLIC_KEYS=%s:%s\n", path, *id, base64.StdEncoding.EncodeToString(pub))
	return nil
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyFile := fs.String("key", "", "private key file from keygen")
	id := fs.String("id", "", "key id")
	tenant := fs.String("tenant", "", "tenant UUID")
	plan := fs.String("plan", "team", "plan name")
	devices := fs.Int("devices", 50, "max devices")
	runs := fs.Int("runs", 10, "max concurrent run devices")
	workers := fs.Int("workers", 5, "max workers")
	days := fs.Int("days", 365, "validity in days")
	features := fs.String("features", "", "comma separated feature flags")
	_ = fs.Parse(args)
	if !reID.MatchString(*id) || !reUUID.MatchString(*tenant) {
		return errors.New("-id and a lowercase UUID -tenant are required")
	}
	if *devices < 1 || *runs < 1 || *workers < 1 || *days < 1 || *days > 3650 {
		return errors.New("limits and -days must be positive (days <= 3650)")
	}
	raw, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(k) != ed25519.PrivateKeySize {
		return errors.New("invalid private key file")
	}
	now := time.Now().UTC().Truncate(time.Second)
	var feats []string
	for _, f := range strings.Split(*features, ",") {
		if f = strings.TrimSpace(f); f != "" {
			feats = append(feats, f)
		}
	}
	p := entitlement.Payload{TenantID: *tenant, Plan: *plan, MaxDevices: *devices, MaxConcurrentRuns: *runs, MaxWorkers: *workers,
		Features: feats, ValidFrom: now.Add(-5 * time.Minute), ValidUntil: now.AddDate(0, 0, *days), Issuer: "licensectl"}
	signed, err := entitlement.Sign(*id, ed25519.PrivateKey(k), p)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(signed)
}
