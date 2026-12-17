package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
)

// Target is a machine a browser console can open a shell on.
type Target struct {
	Name string `json:"name"` // shown in the UI, e.g. "amd1"
	Addr string `json:"addr"` // host:port for SSH, e.g. "10.99.0.2:22"
	User string `json:"user"` // login user on that machine
}

// Config is read from environment variables (see deploy/env.example).
type Config struct {
	Addr         string
	AdminHash    string // bcrypt hash of the admin password
	Secret       []byte // signs session cookies
	Targets      []Target
	KeyPath      string // private key the server uses to log in to targets
	KnownHosts   string // pinned host keys for the targets
	TasksDir     string // optional: read tickets from disk instead of the binary
	CookieSecure bool
	MaxConsoles  int
	AllowLocal   bool // also offer a shell on the machine the server runs on (development only)
}

func LoadConfig() (Config, error) {
	c := Config{
		Addr:         env("LAB_ADDR", "127.0.0.1:8080"),
		AdminHash:    os.Getenv("LAB_ADMIN_HASH"),
		Secret:       []byte(os.Getenv("LAB_SESSION_SECRET")),
		KeyPath:      os.Getenv("LAB_SSH_KEY"),
		KnownHosts:   os.Getenv("LAB_KNOWN_HOSTS"),
		TasksDir:     os.Getenv("LAB_TASKS_DIR"),
		CookieSecure: env("LAB_COOKIE_SECURE", "true") != "false",
		AllowLocal:   os.Getenv("LAB_ALLOW_LOCAL") == "1",
	}
	n, err := strconv.Atoi(env("LAB_MAX_CONSOLES", "6"))
	if err != nil || n < 1 {
		return c, fmt.Errorf("LAB_MAX_CONSOLES must be a positive number")
	}
	c.MaxConsoles = n
	if c.AdminHash == "" {
		return c, errors.New("LAB_ADMIN_HASH is required (create one with: devlab hash-password)")
	}
	if len(c.Secret) < 32 {
		return c, errors.New("LAB_SESSION_SECRET must be at least 32 characters")
	}
	if path := os.Getenv("LAB_TARGETS"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return c, err
		}
		if err := json.Unmarshal(b, &c.Targets); err != nil {
			return c, fmt.Errorf("LAB_TARGETS %s: %w", path, err)
		}
		if len(c.Targets) > 0 && (c.KeyPath == "" || c.KnownHosts == "") {
			return c, errors.New("LAB_SSH_KEY and LAB_KNOWN_HOSTS are required when LAB_TARGETS is set")
		}
	}
	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
