package busybar

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Wire fixtures follow api_apps.c and apps.yaml from firmware 1.6.2-rc.
func TestAppsQueue(t *testing.T) {
	d := newFakeDevice(t)
	d.semver = "29.1.0"
	var cancellations []string
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
			t.Error("expected JSON request")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.RequestURI() {
		case "POST /api/apps/queue":
			const want = `{"operations":[{"app_id":"a.b.c","operation":{"type":"install","url":"https://example.com/a.tgz","version":"1.2.3"}},{"app_id":"com.example.other-1","operation":{"type":"install","url":"https://example.com/b.tgz"}},{"app_id":"com.example.old_app","operation":{"type":"remove"}}]}`
			if string(body) != want {
				t.Errorf("unexpected request %s", body)
			}
			w.WriteHeader(202)
			io.WriteString(w, `{"result":[
				{"app_id":"a.b.c","operation":{"type":"install","version":"1.2.3"},"item_id":0},
				{"app_id":"com.example.other-1","operation":{"type":"install"},"error":"queue_full"},
				{"app_id":"com.example.old_app","operation":{"type":"remove"},"error":"skipped"}]}`)
		case "GET /api/apps/queue":
			io.WriteString(w, `{"result":[
				{"item_id":4294967295,"app_id":"com.example.old_app","operation":{"type":"remove"},"status":"in_progress","detail":{"step":"removing","progress":0}},
				{"item_id":0,"app_id":"a.b.c","operation":{"type":"install","version":"1.2.3"},"status":"pending"}]}`)
		case "POST /api/apps/queue/cancel":
			cancellations = append(cancellations, string(body))
			if string(body) == `{"item_id":4294967295}` {
				writeJSON(w, 404, map[string]string{"error": "Not Found"})
			} else {
				w.WriteHeader(202)
				io.WriteString(w, `{"result":"OK"}`)
			}
		default:
			return false
		}
		return true
	}

	c := d.client(t, Config{})
	ctx := context.Background()
	added, err := c.AppsQueueAdd(ctx, []AppQueueRequestItem{
		{"a.b.c", AppQueueOperation{Type: AppQueueInstall, URL: "https://example.com/a.tgz", Version: "1.2.3"}},
		{"com.example.other-1", AppQueueOperation{Type: AppQueueInstall, URL: "https://example.com/b.tgz"}},
		{"com.example.old_app", AppQueueOperation{Type: AppQueueRemove}},
	})
	if err != nil || len(added.Result) != 3 {
		t.Fatalf("add: %+v, %v", added, err)
	}
	first, failed, skipped := added.Result[0], added.Result[1], added.Result[2]
	if first.ItemID == nil || *first.ItemID != 0 || first.Error != "" || first.AppID != "a.b.c" || first.Operation.Version != "1.2.3" ||
		failed.ItemID != nil || failed.Error != "queue_full" || skipped.ItemID != nil || skipped.Error != "skipped" || skipped.Operation.Type != AppQueueRemove {
		t.Fatalf("partial acceptance lost: %+v", added)
	}

	queue, err := c.AppsQueueGet(ctx)
	if err != nil || len(queue.Result) != 2 {
		t.Fatalf("queue: %+v, %v", queue, err)
	}
	active, pending := queue.Result[0], queue.Result[1]
	if active.ItemID != 4294967295 || active.Status != AppQueueInProgress || active.Detail == nil || active.Detail.Step != "removing" ||
		active.Detail.Progress == nil || *active.Detail.Progress != 0 || pending.Status != AppQueuePending || pending.Detail != nil ||
		pending.ItemID != 0 || pending.AppID != first.AppID || pending.Operation != first.Operation {
		t.Fatalf("queue details: %+v, %+v", queue, active.Detail)
	}
	if err := c.AppsQueueCancel(ctx, *first.ItemID); err != nil {
		t.Fatal(err)
	}
	if err := c.AppsQueueCancelAll(ctx); err != nil {
		t.Fatal(err)
	}
	var httpErr *HTTPError
	if err := c.AppsQueueCancel(ctx, active.ItemID); !errors.As(err, &httpErr) || httpErr.StatusCode != 404 {
		t.Fatalf("missing item: %v", err)
	}
	if got := strings.Join(cancellations, ","); got != `{"item_id":0},{"all":true},{"item_id":4294967295}` {
		t.Errorf("unexpected cancellation requests: %s", got)
	}
}

func TestAppsQueueValidation(t *testing.T) {
	d := newFakeDevice(t)
	c := d.client(t, Config{})
	ctx := context.Background()
	remove := AppQueueOperation{Type: AppQueueRemove}
	tooMany := make([]AppQueueRequestItem, 101)
	for i := range tooMany {
		tooMany[i] = AppQueueRequestItem{"a.b.c", remove}
	}
	for _, ops := range [][]AppQueueRequestItem{
		nil, tooMany,
		{{"one.two", remove}}, {{"A.b.c", remove}}, {{"a..b.c", remove}},
		{{".a.b.c", remove}}, {{"a.b.c.", remove}}, {{"a.b.c/d", remove}},
		{{"a.b." + strings.Repeat("x", 60), remove}},
		{{"a.b.c", AppQueueOperation{Type: AppQueueInstall}}},
		{{"a.b.c", AppQueueOperation{Type: AppQueueRemove, Version: "1.0.0"}}},
		{{"a.b.c", remove}, {"d.e.f", AppQueueOperation{Type: "unknown"}}},
	} {
		if _, err := c.AppsQueueAdd(ctx, ops); err == nil {
			t.Errorf("accepted invalid batch: %+v", ops)
		}
	}
	if got := d.paths(); len(got) != 0 {
		t.Fatalf("sent invalid batch: %v", got)
	}
	if err := (AppQueueRequestItem{"a.b." + strings.Repeat("x", 59), remove}).validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAppsRunningIdle(t *testing.T) {
	d := newFakeDevice(t)
	d.semver = "29.1.0"
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/apps/running" {
			return false
		}
		writeJSON(w, 404, map[string]string{"error": "App is not running"})
		return true
	}
	_, err := d.client(t, Config{}).AppsRunningGet(context.Background())
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != 404 || httpErr.Message != "App is not running" {
		t.Fatalf("idle: %v", err)
	}
}

type appProxyTransport func(*http.Request) (*http.Response, error)

func (f appProxyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAppsCloudAccess(t *testing.T) {
	// Firmware 1.6.2-rc mqtt_http_proxy.c blocks only stage and install for apps.
	const id = "com.example.clock"
	var calls []string
	transport := appProxyTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.busy.app" || r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("unexpected proxy request: %s", r.URL)
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		body := `{"result":"OK"}`
		switch r.URL.Path {
		case "/busybar/version":
			body = `{"api_semver":"29.1.0"}`
		case "/busybar/apps/running":
			body = `{"app_id":"com.example.clock"}`
		case "/busybar/apps/list":
			body = `{"apps":[]}`
		case "/busybar/apps/settings":
			body = `{"version":1,"values":{}}`
		case "/busybar/apps/queue":
			body = `{"result":[]}`
			if r.Method == http.MethodPost {
				body = `{"result":[{"app_id":"com.example.clock","operation":{"type":"remove"},"error":"timeout"}]}`
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, err := New(Config{Token: "test", HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.AppsStage(ctx, []byte("private package")); !errors.Is(err, ErrAppInstallLocalOnly) {
		t.Fatalf("stage: %v", err)
	}
	if err := c.AppsInstall(ctx, 42); !errors.Is(err, ErrAppInstallLocalOnly) || len(calls) != 0 {
		t.Fatalf("install: %v, requests: %v", err, calls)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = c.AppsList(ctx)
	check(err)
	check(c.AppsLaunch(ctx, id))
	running, err := c.AppsRunningGet(ctx)
	check(err)
	if running.AppID != id {
		t.Fatalf("running: %+v", running)
	}
	settings, err := c.AppsSettingsGet(ctx, id)
	check(err)
	check(c.AppsSettingsSet(ctx, id, *settings))
	check(c.AppsSettingsReset(ctx, id))
	check(c.AppsQuit(ctx))
	check(c.AppsRemove(ctx, id))
	_, err = c.AppsQueueGet(ctx)
	check(err)
	added, err := c.AppsQueueAdd(ctx, []AppQueueRequestItem{{id, AppQueueOperation{Type: AppQueueRemove}}})
	check(err)
	if len(added.Result) != 1 || added.Result[0].Error != "timeout" || added.Result[0].ItemID != nil {
		t.Fatalf("queue timeout: %+v", added)
	}
	check(c.AppsQueueCancel(ctx, 0))
	check(c.AppsQueueCancelAll(ctx))
	const want = `GET /busybar/version
GET /busybar/apps/list
POST /busybar/apps/launch?app_id=com.example.clock
GET /busybar/apps/running
GET /busybar/apps/settings?app_id=com.example.clock
PUT /busybar/apps/settings?app_id=com.example.clock
DELETE /busybar/apps/settings?app_id=com.example.clock
POST /busybar/apps/quit
DELETE /busybar/apps?app_id=com.example.clock
GET /busybar/apps/queue
POST /busybar/apps/queue
POST /busybar/apps/queue/cancel
POST /busybar/apps/queue/cancel`
	if got := strings.Join(calls, "\n"); got != want {
		t.Errorf("cloud routes:\n%s", got)
	}
}
