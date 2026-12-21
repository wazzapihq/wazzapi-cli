package cli

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazzapihq/wazzapi-cli/internal/auth"
)

func (a *app) authCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Log in, inspect, and log out of WazzAPI", Args: noArgs}
	cmd.AddCommand(a.loginCommand(), a.statusCommand(), a.logoutCommand(), a.tokenCommand(), a.useCommand())
	return cmd
}

func (a *app) loginCommand() *cobra.Command {
	var issuer, scopes, audience string
	var noOpen, withToken, device bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Log in with OAuth 2.1 in the browser, or save an API key",
		Long: `Log in to WazzAPI and save the credential in the selected profile.

By default the command opens the WazzAPI consent page in the browser. Pick a
workspace there and approve the permissions. The CLI receives an OAuth 2.1
access token and a refresh token from Ory Hydra.

On SSH sessions and machines without a display, the command uses a device
code instead. Open the printed URL on any device, confirm the code, and
approve. --device forces the device code; --device=false forces the browser.

Use --with-token to save an API key read from stdin instead:

  echo "$WAZZAPI_API_KEY" | wazzapi auth login --with-token`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			profile := a.profileName()
			if withToken {
				line, err := bufio.NewReader(a.io.In).ReadString('\n')
				key := strings.TrimSpace(line)
				if key == "" {
					return usageError{fmt.Errorf("--with-token reads an API key from stdin, but stdin is empty: %v", err)}
				}
				if err := a.saveProfile(profile, func(p *auth.Profile) { p.APIKey, p.OAuth = key, nil }); err != nil {
					return err
				}
				fmt.Fprintf(a.io.Err, "Saved API key to profile %q.\n", profile)
				return nil
			}

			client := auth.OAuthClient{}
			issuer = firstNonEmpty(issuer, os.Getenv("WAZZAPI_OAUTH_ISSUER_URL"), auth.DefaultIssuer)
			meta, err := client.Discover(cmd.Context(), issuer)
			if err != nil {
				return err
			}
			if audience == "" {
				client, err := a.sdk(nil)
				if err != nil {
					return err
				}
				audience = client.BaseURL()
			}
			clientID, err := client.Register(cmd.Context(), meta, scopes, audience)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("device") && headless() {
				device = true
				fmt.Fprintln(a.io.Err, "No local browser detected (SSH session or no display). Using a device code; pass --device=false to use the browser.")
			}
			var tok auth.Token
			if device {
				tok, err = client.DeviceLogin(cmd.Context(), meta, clientID, auth.DeviceOptions{
					Scopes:   scopes,
					Audience: audience,
					Prompt: func(code auth.DeviceCode) {
						fmt.Fprintf(a.io.Err, "On any device, open:\n\n  %s\n\nConfirm this code, then choose a workspace:\n\n  %s\n\nWaiting for approval...\n",
							firstNonEmpty(code.VerificationURIComplete, code.VerificationURI), formatUserCode(code.UserCode))
					},
				})
			} else {
				tok, err = client.Login(cmd.Context(), meta, clientID, auth.LoginOptions{
					Scopes:   scopes,
					Audience: audience,
					NoOpen:   noOpen,
					Prompt: func(authURL string) {
						fmt.Fprintf(a.io.Err, "Open this URL to log in, then choose a workspace:\n\n  %s\n\nWaiting for the browser...\n", authURL)
					},
				})
			}
			if err != nil {
				return authError{err}
			}
			session := &auth.OAuthSession{Issuer: meta.Issuer, ClientID: clientID, TokenEndpoint: meta.TokenEndpoint, RevocationEndpoint: meta.RevocationEndpoint}
			auth.ApplyToken(session, tok, time.Now())
			if err := a.saveProfile(profile, func(p *auth.Profile) { p.APIKey, p.OAuth = "", session }); err != nil {
				return err
			}
			claims := tokenClaims(session.AccessToken)
			fmt.Fprintf(a.io.Err, "Logged in to profile %q (workspace %v).\n", profile, claims["org_id"])
			return nil
		},
	}
	cmd.Flags().StringVar(&issuer, "issuer", "", "OAuth issuer URL (env WAZZAPI_OAUTH_ISSUER_URL, default "+auth.DefaultIssuer+")")
	cmd.Flags().StringVar(&scopes, "scopes", auth.DefaultScopes, "space-separated OAuth scopes to request; the consent page limits them to your role")
	cmd.Flags().StringVar(&audience, "audience", "", "token audience to request (default: the API base URL)")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "print the login URL and do not open a browser")
	cmd.Flags().BoolVar(&withToken, "with-token", false, "read an API key from stdin and save it")
	cmd.Flags().BoolVar(&device, "device", false, "log in with a one-time code on another device (default on SSH and headless machines)")
	return cmd
}

// headless reports a session where a local browser cannot reach the loopback
// callback: an SSH session, or Linux without an X11 or Wayland display.
func headless() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return true
	}
	return runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}

// formatUserCode splits an 8-character user code as ABCD-EFGH for reading.
func formatUserCode(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// saveProfile changes one profile and records --base-url in it when given.
func (a *app) saveProfile(name string, change func(*auth.Profile)) error {
	return auth.UpdateConfig(func(cfg *auth.Config) error {
		if cfg.Profiles == nil {
			cfg.Profiles = map[string]auth.Profile{}
		}
		profile := cfg.Profiles[name]
		change(&profile)
		if a.baseURL != "" {
			profile.BaseURL = a.baseURL
		}
		cfg.Profiles[name] = profile
		return nil
	})
}

func (a *app) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active credential and profile",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			profile := a.profileName()
			view := map[string]any{"profile": profile, "base_url": a.resolvedBaseURL()}
			source, err := a.resolver().Source()
			if err != nil {
				view["logged_in"] = false
				view["error"] = err.Error()
				if writeErr := a.writeValue(view); writeErr != nil {
					return writeErr
				}
				return authError{err}
			}
			view["logged_in"] = true
			view["credential"] = string(source)
			if source == auth.SourceOAuth {
				cfg, err := auth.LoadConfig()
				if err != nil {
					return err
				}
				session := cfg.Profiles[profile].OAuth
				claims := tokenClaims(session.AccessToken)
				view["issuer"] = session.Issuer
				view["scope"] = session.Scope
				view["access_token_expires_at"] = session.ExpiresAt
				view["refreshable"] = session.RefreshToken != ""
				view["workspace_id"] = claims["org_id"]
				view["user_id"] = claims["sub"]
			}
			return a.writeValue(view)
		},
	}
}

func (a *app) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Revoke the OAuth session and remove saved credentials from the profile",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			profile := a.profileName()
			var session *auth.OAuthSession
			err := auth.UpdateConfig(func(cfg *auth.Config) error {
				p, ok := cfg.Profiles[profile]
				if !ok {
					return nil
				}
				session = p.OAuth
				p.APIKey, p.OAuth = "", nil
				cfg.Profiles[profile] = p
				return nil
			})
			if err != nil {
				return err
			}
			if session != nil && session.RevocationEndpoint != "" && session.RefreshToken != "" {
				if err := (auth.OAuthClient{}).Revoke(cmd.Context(), session.RevocationEndpoint, session.ClientID, session.RefreshToken); err != nil {
					fmt.Fprintf(a.io.Err, "warning: the OAuth server did not revoke the refresh token: %v\n", err)
				}
			}
			fmt.Fprintf(a.io.Err, "Logged out of profile %q.\n", profile)
			return nil
		},
	}
}

func (a *app) tokenCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "Print the bearer token for use in other tools (keep it secret)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, _, err := a.resolver().Token(cmd.Context(), false)
			if err != nil {
				return authError{err}
			}
			fmt.Fprintln(a.io.Out, token)
			return nil
		},
	}
}

func (a *app) useCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "use <profile>",
		Short: "Make a saved profile the default",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return auth.UpdateConfig(func(cfg *auth.Config) error {
				if _, ok := cfg.Profiles[args[0]]; !ok {
					return usageError{errors.New("unknown profile " + args[0] + "; log in with --profile " + args[0] + " first")}
				}
				cfg.CurrentProfile = args[0]
				return nil
			})
		},
	}
}

// tokenClaims decodes JWT claims for display only. The engine verifies the
// signature; the CLI never makes a decision from these claims.
func tokenClaims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return map[string]any{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return map[string]any{}
	}
	claims := map[string]any{}
	_ = json.Unmarshal(raw, &claims)
	if ext, ok := claims["ext"].(map[string]any); ok && claims["org_id"] == nil {
		claims["org_id"] = ext["org_id"]
	}
	return claims
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
