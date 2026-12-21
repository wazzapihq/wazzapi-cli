// Package auth holds CLI credentials. The CLI uses the same credentials as
// apps/mcp-go: a static WazzAPI API key or an Ory Hydra OAuth 2.1 access
// token (ADR 0055). Both go to the engine as Authorization: Bearer.
//
// The config file is written atomically with mode 0600. Token refresh runs
// under a lock file because Hydra rotates refresh tokens and treats a reused
// refresh token as theft, which revokes the whole token family.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const DefaultProfile = "default"

type OAuthSession struct {
	Issuer             string    `json:"issuer"`
	ClientID           string    `json:"client_id"`
	TokenEndpoint      string    `json:"token_endpoint"`
	RevocationEndpoint string    `json:"revocation_endpoint,omitempty"`
	AccessToken        string    `json:"access_token"`
	RefreshToken       string    `json:"refresh_token,omitempty"`
	ExpiresAt          time.Time `json:"expires_at"`
	Scope              string    `json:"scope,omitempty"`
}

type Profile struct {
	BaseURL string        `json:"base_url,omitempty"`
	APIKey  string        `json:"api_key,omitempty"`
	OAuth   *OAuthSession `json:"oauth,omitempty"`
}

type Config struct {
	CurrentProfile string             `json:"current_profile,omitempty"`
	Profiles       map[string]Profile `json:"profiles,omitempty"`
}

func ConfigDir() (string, error) {
	if dir := os.Getenv("WAZZAPI_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wazzapi"), nil
}

func configPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func LoadConfig() (Config, error) {
	path, err := configPath()
	if err != nil {
		return Config{}, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return cfg, nil
}

func saveConfig(cfg Config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// UpdateConfig loads, changes, and saves the config under the lock.
func UpdateConfig(change func(*Config) error) error {
	return withLock(func() error {
		cfg, err := LoadConfig()
		if err != nil {
			return err
		}
		if err := change(&cfg); err != nil {
			return err
		}
		return saveConfig(cfg)
	})
}

const (
	lockWait  = 15 * time.Second
	lockStale = 60 * time.Second
)

func withLock(fn func() error) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock := filepath.Join(dir, "config.lock")
	deadline := time.Now().Add(lockWait)
	for {
		file, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			file.Close()
			defer os.Remove(lock)
			return fn()
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("create %s: %w", lock, err)
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > lockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("config is locked by another wazzapi process; remove %s if no other process runs", lock)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ProfileName applies the precedence --profile > WAZZAPI_PROFILE >
// current_profile > "default".
func ProfileName(flag string, cfg Config) string {
	for _, name := range []string{flag, os.Getenv("WAZZAPI_PROFILE"), cfg.CurrentProfile} {
		if name != "" {
			return name
		}
	}
	return DefaultProfile
}
