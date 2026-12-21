package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wazzapihq/wazzapi-cli/internal/auth"
)

type recorded struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   map[string]any
}

type fakeEngine struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recorded
	respond  func(r recorded) (int, string)
}

func newFakeEngine(t *testing.T, respond func(r recorded) (int, string)) *fakeEngine {
	f := &fakeEngine{respond: respond}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := recorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		_ = json.Unmarshal(raw, &rec.Body)
		f.mu.Lock()
		f.requests = append(f.requests, rec)
		f.mu.Unlock()
		status, body := 200, `{"ok":true}`
		if f.respond != nil {
			status, body = f.respond(rec)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.Close)
	return f
}

func isolate(t *testing.T) {
	t.Setenv("WAZZAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("WAZZAPI_CACHE_DIR", t.TempDir())
	t.Setenv("WAZZAPI_API_KEY", "")
	t.Setenv("WAZZAPI_API_BASE_URL", "")
	t.Setenv("WAZZAPI_PROFILE", "")
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, IO{In: strings.NewReader(""), Out: &out, Err: &errOut})
	return code, out.String(), errOut.String()
}

func TestOperationBuildsRequestFromArgsFlagsAndFields(t *testing.T) {
	isolate(t)
	engine := newFakeEngine(t, nil)
	t.Setenv("WAZZAPI_API_KEY", "env-key")

	code, out, errOut := run(t, "--base-url", engine.URL, "messages", "send",
		"--phone-number", "6281234567890",
		"--whatsapp-account-id", "c053d8ef-6c19-4ecb-9cc5-a4a64be79d92",
		"--content", "hi",
		"--validate-phone=false",
		"-F", "custom_variables.name=Budi",
		"-f", "caption=007")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if strings.TrimSpace(out) != `{"ok":true}` {
		t.Fatalf("stdout %q", out)
	}
	got := engine.requests[0]
	if got.Method != "POST" || got.Path != "/api/v1/messages/send" || got.Auth != "Bearer env-key" {
		t.Fatalf("request %+v", got)
	}
	want := map[string]any{
		"phone_number":        "6281234567890",
		"whatsapp_account_id": "c053d8ef-6c19-4ecb-9cc5-a4a64be79d92",
		"content":             "hi",
		"validate_phone":      false,
		"custom_variables":    map[string]any{"name": "Budi"},
		"caption":             "007",
	}
	gotBody, _ := json.Marshal(got.Body)
	wantBody, _ := json.Marshal(want)
	if string(gotBody) != string(wantBody) {
		t.Fatalf("body %s, want %s", gotBody, wantBody)
	}

	code, _, _ = run(t, "--base-url", engine.URL, "messages", "list", "--limit", "5", "--status", "sent")
	if code != ExitOK || engine.requests[1].Query != "limit=5&status=sent" {
		t.Fatalf("exit %d query %q", code, engine.requests[1].Query)
	}
}

func TestOperationRejectsUnsafePathAndMissingRequiredFieldsWithoutCalling(t *testing.T) {
	isolate(t)
	engine := newFakeEngine(t, nil)
	t.Setenv("WAZZAPI_API_KEY", "k")

	for _, args := range [][]string{
		{"devices", "get", "../admin"},
		{"messages", "send", "--content", "hi"},
	} {
		code, _, errOut := run(t, append([]string{"--base-url", engine.URL}, args...)...)
		if code != ExitUsage {
			t.Errorf("%v: exit %d, want %d (%s)", args, code, ExitUsage, errOut)
		}
	}
	if len(engine.requests) != 0 {
		t.Fatalf("sent %d requests for invalid input", len(engine.requests))
	}
}

func TestAPIErrorsMapToExitCodesWithBodyOnStderr(t *testing.T) {
	isolate(t)
	engine := newFakeEngine(t, func(recorded) (int, string) { return 422, `{"detail":"bad phone"}` })
	t.Setenv("WAZZAPI_API_KEY", "k")

	code, out, errOut := run(t, "--base-url", engine.URL, "devices", "list")
	if code != ExitValidation || out != "" || !strings.Contains(errOut, "bad phone") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
}

func saveOAuth(t *testing.T, session auth.OAuthSession) {
	t.Helper()
	err := auth.UpdateConfig(func(cfg *auth.Config) error {
		cfg.Profiles = map[string]auth.Profile{auth.DefaultProfile: {OAuth: &session}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCredentialPrecedenceFlagThenEnvThenProfile(t *testing.T) {
	isolate(t)
	engine := newFakeEngine(t, nil)
	saveOAuth(t, auth.OAuthSession{AccessToken: "saved-token", ExpiresAt: time.Now().Add(time.Hour)})

	run(t, "--base-url", engine.URL, "devices", "list")
	t.Setenv("WAZZAPI_API_KEY", "env-key")
	run(t, "--base-url", engine.URL, "devices", "list")
	run(t, "--base-url", engine.URL, "--api-key", "flag-key", "devices", "list")

	got := []string{engine.requests[0].Auth, engine.requests[1].Auth, engine.requests[2].Auth}
	want := []string{"Bearer saved-token", "Bearer env-key", "Bearer flag-key"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d auth %q, want %q", i, got[i], want[i])
		}
	}
}

// A 401 on a saved OAuth session refreshes once, retries, and persists the
// rotated refresh token. Losing the rotated token would log the user out on
// the next refresh because Hydra rejects reused refresh tokens.
func TestOAuthRefreshesOn401AndPersistsRotatedRefreshToken(t *testing.T) {
	isolate(t)
	var refreshForms []string
	hydra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		refreshForms = append(refreshForms, r.Form.Get("refresh_token"))
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("refresh_token") != "rt-1" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"reused"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"at-2","refresh_token":"rt-2","expires_in":900}`))
	}))
	defer hydra.Close()
	engine := newFakeEngine(t, func(r recorded) (int, string) {
		if r.Auth != "Bearer at-2" {
			return 401, `{"detail":"expired"}`
		}
		return 200, `{"items":[]}`
	})
	saveOAuth(t, auth.OAuthSession{ClientID: "cli", TokenEndpoint: hydra.URL, AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: time.Now().Add(time.Hour)})

	code, out, errOut := run(t, "--base-url", engine.URL, "devices", "list")
	if code != ExitOK || strings.TrimSpace(out) != `{"items":[]}` {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
	cfg, _ := auth.LoadConfig()
	session := cfg.Profiles[auth.DefaultProfile].OAuth
	if session.AccessToken != "at-2" || session.RefreshToken != "rt-2" {
		t.Fatalf("session not rotated: %+v", session)
	}

	saveOAuth(t, auth.OAuthSession{ClientID: "cli", TokenEndpoint: hydra.URL, AccessToken: "at-2", RefreshToken: "rt-2", ExpiresAt: time.Now().Add(-time.Minute)})
	code, _, _ = run(t, "--base-url", engine.URL, "devices", "list")
	if code != ExitAuth {
		t.Fatalf("revoked refresh token: exit %d, want %d", code, ExitAuth)
	}
	cfg, _ = auth.LoadConfig()
	if cfg.Profiles[auth.DefaultProfile].OAuth != nil {
		t.Fatal("a revoked session must be removed from the profile")
	}
	if strings.Join(refreshForms, ",") != "rt-1,rt-2" {
		t.Fatalf("refresh tokens sent: %v", refreshForms)
	}
}
