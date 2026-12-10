// Package config loads control-plane configuration from the environment.
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config for the control plane.
type Config struct {
	ListenAddr        string
	PublicURL         string
	DatabaseURL       string
	NATSURL           string // "embedded", "memory" or nats://...
	NATSDataDir       string
	JWTSecret         []byte
	TicketSecret      []byte
	ArtifactSecret    []byte
	SecretsKey        []byte // 32 bytes AES-256-GCM
	ArtifactDir       string
	AuthMode          string // local | supabase
	SupabaseJWTSecret []byte
	EntitlementKeys   map[string]string // key id -> base64 ed25519 public key
	SeedDemo          bool
	DemoPassword      string
	DevEnrollFile     string
	WebDir            string
	VisionURL         string
	CORSOrigins       []string
	HeartbeatTimeout  time.Duration
	OperationLease    time.Duration
	MetricsToken      string
	ReconcileEvery    time.Duration
	AllowPrivateHTTP  bool
	// LocalMode is the single-user desktop configuration (ADR 0006): one implicit owner, no password login.
	// It is set only by the desktop core, never from the environment.
	LocalMode bool
	// WSBase is the loopback WebSocket base URL (ws://127.0.0.1:port) the desktop UI uses for live streams.
	WSBase string
	// WSOriginHosts are extra Origin hosts accepted on WebSocket upgrades (desktop webview origins).
	WSOriginHosts []string
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// Derive returns a purpose-specific key from the master secret.
func Derive(master []byte, label string) []byte {
	h := sha256.Sum256(append(append([]byte{}, master...), []byte("|"+label)...))
	return h[:]
}

// Load reads and validates the environment.
func Load() (*Config, error) {
	c := &Config{
		ListenAddr:       env("LISTEN_ADDR", ":8080"),
		PublicURL:        strings.TrimRight(env("PUBLIC_URL", "http://127.0.0.1:8080"), "/"),
		DatabaseURL:      env("DATABASE_URL", ""),
		NATSURL:          env("NATS_URL", "embedded"),
		NATSDataDir:      env("NATS_DATA_DIR", "./data/nats"),
		ArtifactDir:      env("ARTIFACT_DIR", "./data/artifacts"),
		AuthMode:         env("AUTH_MODE", "local"),
		SeedDemo:         env("SEED_DEMO", "false") == "true",
		DemoPassword:     env("DEMO_PASSWORD", ""),
		DevEnrollFile:    env("DEV_ENROLL_TOKEN_FILE", ""),
		WebDir:           env("WEB_DIR", ""),
		VisionURL:        env("VISION_URL", ""),
		MetricsToken:     env("METRICS_TOKEN", ""),
		EntitlementKeys:  map[string]string{},
		AllowPrivateHTTP: env("ALLOW_PRIVATE_HTTP_INTEGRATIONS", "false") == "true",
	}
	if c.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	secret := env("JWT_SECRET", "")
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 characters (generate with: openssl rand -hex 32)")
	}
	c.JWTSecret = []byte(secret)
	c.TicketSecret = Derive(c.JWTSecret, "ticket")
	c.ArtifactSecret = Derive(c.JWTSecret, "artifact")
	sk := env("SECRETS_KEY", "")
	key, err := base64.StdEncoding.DecodeString(sk)
	if err != nil || len(key) != 32 {
		return nil, errors.New("SECRETS_KEY must be 32 bytes base64 (generate with: openssl rand -base64 32)")
	}
	c.SecretsKey = key
	if c.AuthMode != "local" && c.AuthMode != "supabase" {
		return nil, fmt.Errorf("AUTH_MODE must be local or supabase")
	}
	if c.AuthMode == "supabase" {
		s := env("SUPABASE_JWT_SECRET", "")
		if s == "" {
			return nil, errors.New("SUPABASE_JWT_SECRET required when AUTH_MODE=supabase")
		}
		c.SupabaseJWTSecret = []byte(s)
	}
	for _, kv := range strings.Split(env("ENTITLEMENT_PUBLIC_KEYS", ""), ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		id, pub, ok := strings.Cut(kv, ":")
		if !ok {
			return nil, fmt.Errorf("ENTITLEMENT_PUBLIC_KEYS entries must be keyid:base64")
		}
		c.EntitlementKeys[id] = pub
	}
	if o := env("CORS_ORIGINS", ""); o != "" {
		c.CORSOrigins = strings.Split(o, ",")
	}
	c.HeartbeatTimeout = dur("HEARTBEAT_TIMEOUT", 30*time.Second)
	c.OperationLease = dur("OPERATION_LEASE", 60*time.Second)
	c.ReconcileEvery = dur("RECONCILE_INTERVAL", 2*time.Second)
	return c, nil
}

func dur(k string, def time.Duration) time.Duration {
	v := env(k, "")
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if s, err := strconv.Atoi(v); err == nil {
		return time.Duration(s) * time.Second
	}
	return def
}
