package auth

// OAuth 2.1 public-client login against Ory Hydra (ADR 0055). Each login
// registers a new public client through Dynamic Client Registration
// (RFC 7591), so a client that the stale-client cleanup job removed never
// breaks login. The redirect URI is http://127.0.0.1/callback. Hydra matches
// loopback redirect URIs on any port (RFC 8252, section 7.3), so each login
// listens on a free port. The loopback login uses authorization code with
// PKCE S256.
//
// Headless machines use the device authorization grant (RFC 8628) instead.
// The CLI shows a short user code. The user enters it on the apps/ui page
// /oauth/device on any device, then passes the normal login and consent
// pages. The CLI polls the token endpoint until the user finishes.
//
// The client registers with the API base URL as its only audience and asks
// for that audience. Hydra checks the granted audience against the client
// audience on every refresh. A client that omits `audience` gets every
// allowlisted audience from the consent page, and its refresh then fails.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultIssuer = "https://auth.wazzapi.com"
	DefaultScopes = "offline_access admin:read admin:write messages:send contacts:write campaigns:write"
	callbackPath  = "/callback"
	clientName    = "WazzAPI CLI"
	loginTimeout  = 5 * time.Minute
	deviceGrant   = "urn:ietf:params:oauth:grant-type:device_code"
)

var ErrInvalidGrant = errors.New("the OAuth session expired or was revoked")

type Metadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	RegistrationEndpoint  string `json:"registration_endpoint"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
	// DeviceAuthorizationEndpoint is empty when the server has no RFC 8628 support.
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
}

type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

type OAuthClient struct {
	HTTP *http.Client
}

func (c OAuthClient) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Discover reads RFC 8414 metadata, with OIDC discovery as the second source.
func (c OAuthClient) Discover(ctx context.Context, issuer string) (Metadata, error) {
	issuer = strings.TrimRight(issuer, "/")
	var lastErr error
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		var meta Metadata
		if err := c.getJSON(ctx, issuer+path, &meta); err != nil {
			lastErr = err
			continue
		}
		if meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" {
			lastErr = fmt.Errorf("%s%s has no authorization or token endpoint", issuer, path)
			continue
		}
		return meta, nil
	}
	return Metadata{}, fmt.Errorf("discover OAuth server %s: %w", issuer, lastErr)
}

func (c OAuthClient) Register(ctx context.Context, meta Metadata, scopes, audience string) (string, error) {
	if meta.RegistrationEndpoint == "" {
		return "", fmt.Errorf("OAuth server %s does not advertise a registration_endpoint", meta.Issuer)
	}
	payload, _ := json.Marshal(map[string]any{
		"client_name":                clientName,
		"redirect_uris":              []string{"http://127.0.0.1" + callbackPath},
		"grant_types":                []string{"authorization_code", "refresh_token", deviceGrant},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"scope":                      scopes,
		"audience":                   []string{audience},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegistrationEndpoint, strings.NewReader(string(payload)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := c.doJSON(req, &out); err != nil {
		return "", fmt.Errorf("register OAuth client: %w", err)
	}
	if out.ClientID == "" {
		return "", fmt.Errorf("register OAuth client: response has no client_id")
	}
	return out.ClientID, nil
}

type LoginOptions struct {
	Scopes   string
	Audience string
	NoOpen   bool
	// Prompt receives the authorization URL. The caller prints it.
	Prompt func(authURL string)
}

// Login runs the authorization code flow with PKCE on a loopback listener.
func (c OAuthClient) Login(ctx context.Context, meta Metadata, clientID string, opts LoginOptions) (Token, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Token{}, fmt.Errorf("start loopback listener: %w", err)
	}
	defer listener.Close()
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", listener.Addr().(*net.TCPAddr).Port, callbackPath)

	verifier, state := randomString(), randomString()
	challenge := sha256.Sum256([]byte(verifier))
	authURL, err := url.Parse(meta.AuthorizationEndpoint)
	if err != nil {
		return Token{}, fmt.Errorf("parse authorization endpoint: %w", err)
	}
	query := authURL.Query()
	query.Set("response_type", "code")
	query.Set("client_id", clientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("scope", opts.Scopes)
	query.Set("audience", opts.Audience)
	query.Set("state", state)
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	query.Set("code_challenge_method", "S256")
	authURL.RawQuery = query.Encode()

	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "unknown login state", http.StatusBadRequest)
			return
		}
		res := result{code: q.Get("code")}
		switch {
		case q.Get("error") != "":
			res = result{err: fmt.Errorf("authorization failed: %s %s", q.Get("error"), q.Get("error_description"))}
		case res.code == "":
			res = result{err: errors.New("OAuth callback has no authorization code")}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if res.err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, "<h1>WazzAPI CLI login failed</h1><p>Return to the terminal for details.</p>")
		} else {
			fmt.Fprint(w, "<h1>WazzAPI CLI is signed in</h1><p>You can close this tab.</p>")
		}
		select {
		case results <- res:
		default:
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	if opts.Prompt != nil {
		opts.Prompt(authURL.String())
	}
	if !opts.NoOpen {
		openBrowser(authURL.String())
	}

	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return Token{}, fmt.Errorf("login did not finish: %w", ctx.Err())
	case res := <-results:
		if res.err != nil {
			return Token{}, res.err
		}
		return c.token(ctx, meta.TokenEndpoint, url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {res.code},
			"redirect_uri":  {redirectURI},
			"client_id":     {clientID},
			"code_verifier": {verifier},
		})
	}
}

type DeviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type DeviceOptions struct {
	Scopes   string
	Audience string
	// Prompt receives the user code and the verification URLs. The caller prints them.
	Prompt func(DeviceCode)
	// PollStep is the shortest poll interval and the slow_down increment.
	// Zero means the RFC 8628 value of 5s. Tests set a small value.
	PollStep time.Duration
}

// DeviceLogin runs the device authorization grant (RFC 8628, sections 3.1-3.5).
func (c OAuthClient) DeviceLogin(ctx context.Context, meta Metadata, clientID string, opts DeviceOptions) (Token, error) {
	if meta.DeviceAuthorizationEndpoint == "" {
		return Token{}, fmt.Errorf("OAuth server %s does not support device login; log in in a browser or use --with-token", meta.Issuer)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.DeviceAuthorizationEndpoint, strings.NewReader(url.Values{
		"client_id": {clientID},
		"scope":     {opts.Scopes},
		"audience":  {opts.Audience},
	}.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var code DeviceCode
	if err := c.doJSON(req, &code); err != nil {
		return Token{}, fmt.Errorf("request device code: %w", err)
	}
	if code.DeviceCode == "" || code.UserCode == "" {
		return Token{}, errors.New("device authorization response has no device_code or user_code")
	}
	if opts.Prompt != nil {
		opts.Prompt(code)
	}

	step := opts.PollStep
	if step <= 0 {
		step = 5 * time.Second
	}
	interval := max(time.Duration(code.Interval)*time.Second, step)
	expiresIn := time.Duration(code.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = loginTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, expiresIn)
	defer cancel()
	form := url.Values{"grant_type": {deviceGrant}, "device_code": {code.DeviceCode}, "client_id": {clientID}}
	for {
		select {
		case <-ctx.Done():
			return Token{}, fmt.Errorf("device login did not finish: %w", ctx.Err())
		case <-time.After(interval):
		}
		tok, err := c.token(ctx, meta.TokenEndpoint, form)
		var oauthErr *oauthError
		switch {
		case err == nil:
			return tok, nil
		case errors.As(err, &oauthErr) && oauthErr.Code == "authorization_pending":
		case errors.As(err, &oauthErr) && oauthErr.Code == "slow_down":
			interval += step
		case errors.As(err, &oauthErr) && oauthErr.Code == "access_denied":
			return Token{}, errors.New("device login was denied in the browser")
		case errors.As(err, &oauthErr) && oauthErr.Code == "expired_token":
			return Token{}, errors.New("the device code expired; run the login again")
		default:
			return Token{}, err
		}
	}
}

func (c OAuthClient) Refresh(ctx context.Context, tokenEndpoint, clientID, refreshToken string) (Token, error) {
	return c.token(ctx, tokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
}

// Revoke revokes a token (RFC 7009). Hydra revokes the whole token family
// for a refresh token.
func (c OAuthClient) Revoke(ctx context.Context, endpoint, clientID, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(url.Values{"token": {token}, "client_id": {clientID}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.doJSON(req, nil)
}

func (c OAuthClient) token(ctx context.Context, endpoint string, form url.Values) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok Token
	if err := c.doJSON(req, &tok); err != nil {
		var oauthErr *oauthError
		if errors.As(err, &oauthErr) && oauthErr.Code == "invalid_grant" {
			return Token{}, fmt.Errorf("%w: %s", ErrInvalidGrant, oauthErr.Description)
		}
		return Token{}, fmt.Errorf("token request: %w", err)
	}
	if tok.AccessToken == "" {
		return Token{}, errors.New("token response has no access_token")
	}
	return tok, nil
}

type oauthError struct {
	Status      int
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("OAuth server returned HTTP %d", e.Status)
	}
	return strings.TrimSpace(fmt.Sprintf("%s: %s", e.Code, e.Description))
}

func (c OAuthClient) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	return c.doJSON(req, out)
}

func (c OAuthClient) doJSON(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		oauthErr := &oauthError{Status: resp.StatusCode}
		_ = json.Unmarshal(raw, oauthErr)
		return oauthErr
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func randomString() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func openBrowser(target string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}
