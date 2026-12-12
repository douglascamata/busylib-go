// Package secretquery protects credentials that the device requires in a URL.
package secretquery

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Client prevents redirects from copying the query into a Referer header.
// Leave the caller's client and its redirect policy unchanged for other requests.
func Client(base *http.Client) *http.Client {
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

// Redact removes the query from a transport error while preserving its cause.
func Redact(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		if addr, _, ok := strings.Cut(u.URL, "?"); ok {
			return &url.Error{Op: u.Op, URL: addr, Err: u.Err}
		}
	}
	return err
}
