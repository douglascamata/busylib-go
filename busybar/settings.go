package busybar

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"

	"golang.org/x/mod/semver"
)

type HTTPAccessMode string

const (
	HTTPAccessDisabled HTTPAccessMode = "disabled"
	HTTPAccessEnabled  HTTPAccessMode = "enabled"
	HTTPAccessKey      HTTPAccessMode = "key"
)

type HTTPAccessInfo struct {
	Mode     HTTPAccessMode `json:"mode"`
	KeyValid bool           `json:"key_valid"`
}

type HTTPAccessParams struct {
	Mode HTTPAccessMode
	// Key is required for HTTPAccessKey. Use 4 to 10 digits on older devices.
	// API 29.1.0 and later accept 4 to 32 ASCII letters and digits.
	Key string
}

type NameInfo struct {
	Name string `json:"name"`
}

var (
	accessPINRe = regexp.MustCompile(`^[0-9]{4,10}$`)
	accessKeyRe = regexp.MustCompile(`^[A-Za-z0-9]{4,32}$`)
)

// SettingsAccessGet returns the HTTP access mode.
func (c *Client) SettingsAccessGet(ctx context.Context) (*HTTPAccessInfo, error) {
	var out HTTPAccessInfo
	return &out, c.do(ctx, request{method: http.MethodGet, path: "/access"}, &out)
}

// SettingsAccessSet changes the HTTP access mode and password.
func (c *Client) SettingsAccessSet(ctx context.Context, params HTTPAccessParams) error {
	if params.Mode == HTTPAccessKey && params.Key == "" {
		return errors.New("busybar: key mode requires an access key")
	}
	req := request{
		method: http.MethodPost,
		path:   "/access",
		query:  url.Values{"mode": {string(params.Mode)}},
	}
	if params.Key != "" {
		if !accessKeyRe.MatchString(params.Key) {
			return errors.New("busybar: access key must contain 4 to 32 ASCII letters or digits")
		}
		req.query.Set("key", params.Key)
		req.secretQuery = true
		if !accessPINRe.MatchString(params.Key) {
			req.checkVersion = checkAccessKeyVersion
		}
	}
	return c.do(ctx, req, nil)
}

func checkAccessKeyVersion(version string) error {
	if semver.Compare("v"+version, "v29.1.0") < 0 {
		return errors.New("busybar: use a 4 to 10 digit PIN unless the device supports API 29.1.0 or later")
	}
	return nil
}

// SettingsNameGet returns the device name.
func (c *Client) SettingsNameGet(ctx context.Context) (*NameInfo, error) {
	var out NameInfo
	return &out, c.do(ctx, request{method: http.MethodGet, path: "/name"}, &out)
}

// SettingsNameSet renames the device.
func (c *Client) SettingsNameSet(ctx context.Context, name string) error {
	req, err := jsonRequest(http.MethodPost, "/name", NameInfo{Name: name})
	if err != nil {
		return err
	}
	return c.do(ctx, req, nil)
}
