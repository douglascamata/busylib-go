package busybar

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestSettingsAccessSet(t *testing.T) {
	for _, tc := range []struct {
		name, version         string
		mode                  HTTPAccessMode
		key                   string
		wantVersion, wantPost bool
	}{
		{"missing key", "29.1.0", HTTPAccessKey, "", false, false},
		{"too short", "29.1.0", HTTPAccessKey, "123", false, false},
		{"too long", "29.1.0", HTTPAccessKey, strings.Repeat("x", 33), false, false},
		{"punctuation", "29.1.0", HTTPAccessKey, "abcd!", false, false},
		{"non ASCII", "29.1.0", HTTPAccessKey, "abcdé", false, false},
		{"optional but invalid", "29.1.0", HTTPAccessEnabled, "ab c", false, false},
		{"no key", "27.16.0", HTTPAccessDisabled, "", true, true},
		{"short PIN", "27.16.0", HTTPAccessKey, "0123", true, true},
		{"long PIN", "27.16.0", HTTPAccessKey, "0123456789", true, true},
		{"old firmware", "27.16.0", HTTPAccessKey, "aB12", true, false},
		{"before change", "29.0.0", HTTPAccessKey, "12345678901", true, false},
		{"invalid version", "unknown", HTTPAccessKey, "aB12", true, false},
		{"RC PIN", "29.1.0", HTTPAccessKey, "1234", true, true},
		{"RC short", "29.1.0", HTTPAccessKey, "aB12", true, true},
		{"RC long", "29.1.0", HTTPAccessKey, strings.Repeat("aB12", 8), true, true},
		{"future", "30.0.0", HTTPAccessKey, "12345678901", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newFakeDevice(t)
			d.semver = tc.version
			d.handle = func(w http.ResponseWriter, r *http.Request) bool {
				q := r.URL.Query()
				if r.Method != http.MethodPost || r.URL.Path != "/api/access" || q.Get("mode") != string(tc.mode) || q.Get("key") != tc.key {
					t.Error("unexpected access request")
				}
				w.WriteHeader(200)
				return true
			}
			c := d.client(t, Config{})
			err := c.SettingsAccessSet(t.Context(), HTTPAccessParams{Mode: tc.mode, Key: tc.key})
			if (err == nil) != tc.wantPost {
				t.Fatal("unexpected access result")
			}
			if err != nil && tc.key != "" && strings.Contains(err.Error(), tc.key) {
				t.Error("error contains the access key")
			}
			versions := int(d.versions.Load())
			if (versions == 1) != tc.wantVersion || (len(d.paths()) > versions) != tc.wantPost {
				t.Fatal("unexpected version or access request count")
			}
		})
	}
}

func TestSettingsAccessSetRechecksAfter405(t *testing.T) {
	d := newFakeDevice(t)
	d.semver = "27.16.0"
	c := d.client(t, Config{})
	c.apiSemver = "29.1.0"
	err := c.SettingsAccessSet(t.Context(), HTTPAccessParams{Mode: HTTPAccessKey, Key: "aB12"})
	if err == nil || len(d.paths()) != 2 || c.APISemver() != d.semver {
		t.Fatal("expected a version refresh without retrying the incompatible key")
	}
}

func TestSettingsAccessSetTransportError(t *testing.T) {
	d := newFakeDevice(t)
	c := d.client(t, Config{})
	c.apiSemver = "29.1.0"
	d.Close()
	err := c.SettingsAccessSet(t.Context(), HTTPAccessParams{Mode: HTTPAccessKey, Key: "Test1234"})
	var u *url.Error
	if !errors.As(err, &u) || strings.Contains(err.Error(), "Test1234") || strings.Contains(u.URL, "Test1234") {
		t.Fatal("expected a transport error without the access key")
	}
}

func TestSettingsAccessSetDoesNotForwardKeyOnRedirect(t *testing.T) {
	d := newFakeDevice(t)
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, "/other", http.StatusFound)
		return true
	}
	c := d.client(t, Config{})
	err := c.SettingsAccessSet(t.Context(), HTTPAccessParams{Mode: HTTPAccessKey, Key: "1234"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusFound || len(d.paths()) != 2 {
		t.Fatal("expected to stop at the redirect")
	}
}
