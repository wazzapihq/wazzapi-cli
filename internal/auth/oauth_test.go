package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDeviceHydra serves /device and /token. The token endpoint returns the
// given errors in order, then a token.
func fakeDeviceHydra(t *testing.T, tokenErrors ...string) (Metadata, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var deviceForm []string
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/device":
			deviceForm = append(deviceForm, r.PostForm.Encode())
			_, _ = w.Write([]byte(`{"device_code":"dc-1","user_code":"ABCDEFGH","verification_uri":"https://auth.test/oauth2/device/verify","verification_uri_complete":"https://auth.test/oauth2/device/verify?user_code=ABCDEFGH","expires_in":60,"interval":0}`))
		case "/token":
			if r.PostForm.Get("grant_type") != deviceGrant || r.PostForm.Get("device_code") != "dc-1" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
				return
			}
			if polls < len(tokenErrors) {
				polls++
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": tokenErrors[polls-1]})
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"at-1","refresh_token":"rt-1","expires_in":900,"token_type":"bearer"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return Metadata{Issuer: srv.URL, TokenEndpoint: srv.URL + "/token", DeviceAuthorizationEndpoint: srv.URL + "/device"}, &deviceForm
}

func TestDeviceLoginPollsThroughPendingAndSlowDown(t *testing.T) {
	meta, deviceForm := fakeDeviceHydra(t, "authorization_pending", "slow_down", "authorization_pending")
	var prompted DeviceCode
	tok, err := OAuthClient{}.DeviceLogin(context.Background(), meta, "cli-1", DeviceOptions{
		Scopes: "offline_access admin:read", Audience: "https://api.test",
		Prompt:   func(code DeviceCode) { prompted = code },
		PollStep: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if tok.AccessToken != "at-1" || tok.RefreshToken != "rt-1" {
		t.Fatalf("token = %+v", tok)
	}
	if prompted.UserCode != "ABCDEFGH" || !strings.Contains(prompted.VerificationURIComplete, "user_code=ABCDEFGH") {
		t.Fatalf("prompt got %+v", prompted)
	}
	form := strings.Join(*deviceForm, "&")
	for _, want := range []string{"client_id=cli-1", "audience=https%3A%2F%2Fapi.test", "scope=offline_access+admin%3Aread"} {
		if !strings.Contains(form, want) {
			t.Fatalf("device request %q lacks %q", form, want)
		}
	}
}

func TestDeviceLoginStopsOnDenyAndExpiry(t *testing.T) {
	for code, want := range map[string]string{"access_denied": "denied", "expired_token": "expired"} {
		meta, _ := fakeDeviceHydra(t, "authorization_pending", code)
		_, err := OAuthClient{}.DeviceLogin(context.Background(), meta, "cli-1", DeviceOptions{PollStep: time.Millisecond})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want it to mention %q", code, err, want)
		}
	}
}

func TestDeviceLoginNeedsDeviceEndpoint(t *testing.T) {
	_, err := OAuthClient{}.DeviceLogin(context.Background(), Metadata{Issuer: "https://auth.test"}, "cli-1", DeviceOptions{})
	if err == nil || !strings.Contains(err.Error(), "does not support device login") {
		t.Fatalf("err = %v", err)
	}
}
