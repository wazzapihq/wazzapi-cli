package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const refreshMargin = 30 * time.Second

var ErrNoCredential = errors.New("no WazzAPI credential: run `wazzapi auth login`, or set WAZZAPI_API_KEY")

type Source string

const (
	SourceFlag   Source = "--api-key flag"
	SourceEnv    Source = "WAZZAPI_API_KEY"
	SourceAPIKey Source = "saved API key"
	SourceOAuth  Source = "saved OAuth session"
)

// Resolver picks the bearer token with the precedence
// --api-key > WAZZAPI_API_KEY > the saved profile (API key or OAuth session).
type Resolver struct {
	FlagAPIKey string
	Profile    string
	OAuth      OAuthClient
	Now        func() time.Time
}

func (r Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r Resolver) Source() (Source, error) {
	if strings.TrimSpace(r.FlagAPIKey) != "" {
		return SourceFlag, nil
	}
	if strings.TrimSpace(os.Getenv("WAZZAPI_API_KEY")) != "" {
		return SourceEnv, nil
	}
	cfg, err := LoadConfig()
	if err != nil {
		return "", err
	}
	profile := cfg.Profiles[r.Profile]
	switch {
	case profile.APIKey != "":
		return SourceAPIKey, nil
	case profile.OAuth != nil:
		return SourceOAuth, nil
	}
	return "", ErrNoCredential
}

// Token returns the bearer token. A saved OAuth session refreshes when the
// access token expires within 30 seconds, or when force is true because the
// engine rejected the current token with 401.
func (r Resolver) Token(ctx context.Context, force bool) (string, Source, error) {
	if key := strings.TrimSpace(r.FlagAPIKey); key != "" {
		return key, SourceFlag, nil
	}
	if key := strings.TrimSpace(os.Getenv("WAZZAPI_API_KEY")); key != "" {
		return key, SourceEnv, nil
	}
	cfg, err := LoadConfig()
	if err != nil {
		return "", "", err
	}
	profile := cfg.Profiles[r.Profile]
	if profile.APIKey != "" {
		return profile.APIKey, SourceAPIKey, nil
	}
	if profile.OAuth == nil {
		return "", "", ErrNoCredential
	}
	if !force && r.fresh(profile.OAuth) {
		return profile.OAuth.AccessToken, SourceOAuth, nil
	}
	token, err := r.refresh(ctx, profile.OAuth.AccessToken)
	return token, SourceOAuth, err
}

// CanRefresh reports whether a 401 retry can help.
func (r Resolver) CanRefresh(source Source) bool {
	if source != SourceOAuth {
		return false
	}
	cfg, err := LoadConfig()
	if err != nil {
		return false
	}
	session := cfg.Profiles[r.Profile].OAuth
	return session != nil && session.RefreshToken != ""
}

func (r Resolver) fresh(session *OAuthSession) bool {
	return session.AccessToken != "" && session.ExpiresAt.After(r.now().Add(refreshMargin))
}

// refresh rotates the session under the config lock. It reloads the config
// inside the lock: when another process already rotated the token that this
// process saw as stale, it uses that token instead of spending the refresh
// token a second time.
func (r Resolver) refresh(ctx context.Context, staleAccessToken string) (string, error) {
	var token string
	err := UpdateConfig(func(cfg *Config) error {
		profile := cfg.Profiles[r.Profile]
		session := profile.OAuth
		if session == nil {
			return ErrNoCredential
		}
		if session.AccessToken != staleAccessToken && r.fresh(session) {
			token = session.AccessToken
			return nil
		}
		if session.RefreshToken == "" {
			return fmt.Errorf("%w; run `wazzapi auth login`", ErrInvalidGrant)
		}
		tok, err := r.OAuth.Refresh(ctx, session.TokenEndpoint, session.ClientID, session.RefreshToken)
		if errors.Is(err, ErrInvalidGrant) {
			profile.OAuth = nil
			cfg.Profiles[r.Profile] = profile
			return nil
		}
		if err != nil {
			return err
		}
		ApplyToken(session, tok, r.now())
		cfg.Profiles[r.Profile] = profile
		token = session.AccessToken
		return nil
	})
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", fmt.Errorf("%w; run `wazzapi auth login`", ErrInvalidGrant)
	}
	return token, nil
}

// ApplyToken copies a token response into the session. Hydra may omit a
// new refresh token; the session then keeps the current one.
func ApplyToken(session *OAuthSession, tok Token, now time.Time) {
	session.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		session.RefreshToken = tok.RefreshToken
	}
	if tok.Scope != "" {
		session.Scope = tok.Scope
	}
	expiresIn := time.Duration(tok.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = 15 * time.Minute
	}
	session.ExpiresAt = now.Add(expiresIn).UTC()
}
