package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultClientID is used when the CLIENT_ID environment variable is empty.
// Leave empty to force users to register their own app (see README).
const DefaultClientID = ""

type Config struct {
	DataDir       string
	ListenAddr    string
	ClientID      string
	Authority     string
	AdminPassword string
	SyncInterval  time.Duration
	MemLimitMB    int64
}

func Load() *Config {
	c := &Config{
		DataDir:       env("DATA_DIR", "/data"),
		ListenAddr:    env("LISTEN_ADDR", ":8080"),
		ClientID:      strings.TrimSpace(env("CLIENT_ID", DefaultClientID)),
		Authority:     strings.Trim(env("AUTHORITY", "consumers"), "/ "),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		MemLimitMB:    int64(envInt("MEM_LIMIT_MB", 64)),
	}
	if c.ClientID == "" {
		c.ClientID = DefaultClientID
	}
	min := envInt("SYNC_INTERVAL_MIN", 15)
	if min < 1 {
		min = 15
	}
	c.SyncInterval = time.Duration(min) * time.Minute
	return c
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil {
		return v
	}
	return def
}
