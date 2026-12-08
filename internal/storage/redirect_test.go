package storage

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A redirect to another origin is not followed when the request carries a
// session token or a customer key: the target never sees them.
func TestRedirectToOtherOriginKeepsSecretsHome(t *testing.T) {
	secrets := []string{"X-Amz-Security-Token", "X-Amz-Server-Side-Encryption-Customer-Key", "X-Amz-Server-Side-Encryption-Customer-Key-Md5", "X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key"}
	for _, header := range secrets {
		t.Run(header, func(t *testing.T) {
			var reached atomic.Bool
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached.Store(true)
			}))
			defer other.Close()
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/moved", http.StatusTemporaryRedirect)
			}))
			defer origin.Close()
			req, _ := http.NewRequest(http.MethodGet, origin.URL, nil)
			req.Header.Set(header, "secret")
			resp, err := newHTTPClient(false, DirectConnection, false).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusTemporaryRedirect {
				t.Errorf("status %d, want the redirect itself returned", resp.StatusCode)
			}
			if reached.Load() {
				t.Errorf("the redirect was followed with %s", header)
			}
		})
	}
}

// Redirects that leave no secret behind are followed as before: to another
// origin without one, and to the same origin with one.
func TestRedirectIsFollowedWhenNoSecretLeaves(t *testing.T) {
	var gotToken atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken.Store(r.Header.Get("X-Amz-Security-Token"))
	}))
	defer other.Close()
	var self *httptest.Server
	self = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/here":
			http.Redirect(w, r, self.URL+"/done", http.StatusTemporaryRedirect)
		default:
			gotToken.Store(r.Header.Get("X-Amz-Security-Token"))
		}
	}))
	defer self.Close()
	client := newHTTPClient(false, DirectConnection, false)
	for _, tc := range []struct{ path, token, want string }{
		{"/away", "", ""},
		{"/here", "tok", "tok"},
	} {
		gotToken.Store("unset")
		req, _ := http.NewRequest(http.MethodGet, self.URL+tc.path, nil)
		if tc.token != "" {
			req.Header.Set("X-Amz-Security-Token", tc.token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || gotToken.Load() != tc.want {
			t.Errorf("%s: status %d, token %q; want 200 and %q", tc.path, resp.StatusCode, gotToken.Load(), tc.want)
		}
	}
}

// Ten redirects are still too many, as with the default policy.
func TestRedirectLimitIsKept(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, err := newHTTPClient(false, DirectConnection, false).Get(srv.URL); err == nil {
		t.Fatal("an endless redirect loop ended without an error")
	}
}
