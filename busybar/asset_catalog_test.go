package busybar

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestAssetsDiscover(t *testing.T) {
	dir := func(name string) StorageEntry { return StorageEntry{Type: StorageDir, Name: name} }
	file := func(name string) StorageEntry { return StorageEntry{Type: StorageFile, Name: name} }
	tree := map[string][]StorageEntry{
		"/ext":                               {dir("user_assets"), dir("apps_assets"), dir("apps_data")},
		"/ext/apps_assets":                   {dir("shared"), dir("busy"), dir("other")},
		"/ext/apps_assets/shared":            {dir("images"), dir("sounds"), dir("fonts"), dir("animations")},
		"/ext/apps_assets/shared/images":     {file("logo.image"), file("ignore.png"), dir("fake.image"), file("../bad.image")},
		"/ext/apps_assets/shared/sounds":     {file("alert.snd")},
		"/ext/apps_assets/shared/fonts":      {file("bold.font")},
		"/ext/apps_assets/shared/animations": {file("wave.anim")},
		"/ext/apps_assets/busy":              {dir("themes"), dir("images")},
		"/ext/apps_assets/busy/themes":       {dir("coding"), file("theme.json"), dir("..")},
		"/ext/apps_assets/busy/images":       {file("logo.image")},
		"/ext/user_assets":                   {dir("z"), dir("a"), dir(".."), dir("other/app"), file("ignore.png")},
		"/ext/user_assets/z":                 {file("logo.png"), file("skip.font"), file("ping.snd")},
		"/ext/user_assets/a":                 {file("logo.png"), dir("icons"), dir("."), dir("../escape"), file("a/b.png"), file("logo.image")},
		"/ext/user_assets/a/icons":           {dir("small"), file("bell.wav"), dir("bad\\dir")},
		"/ext/user_assets/a/icons/small":     {file("dot.png"), file("arrow.anim")},
	}
	d := newFakeDevice(t)
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		entries, ok := tree[r.URL.Query().Get("path")]
		if r.Method != http.MethodGet || r.URL.Path != "/api/storage/list" || !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			return false
		}
		writeJSON(w, 200, StorageList{List: entries})
		return true
	}

	got, err := d.client(t, Config{}).AssetsDiscover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Asset{
		{"icons/small/dot", "icons/small/dot.png", AssetImage, "a"},
		{"logo", "busy/images/logo.image", AssetImage, ""},
		{"logo", "shared/images/logo.image", AssetImage, ""},
		{"logo", "logo.image", AssetImage, "a"},
		{"logo", "logo.png", AssetImage, "a"},
		{"logo", "logo.png", AssetImage, "z"},
		{"icons/small/arrow", "icons/small/arrow.anim", AssetAnimation, "a"},
		{"wave", "shared/animations/wave.anim", AssetAnimation, ""},
		{"alert", "shared/sounds/alert.snd", AssetSound, ""},
		{"icons/bell", "icons/bell.wav", AssetSound, "a"},
		{"ping", "ping.snd", AssetSound, "z"},
		{"bold", "shared/fonts/bold.font", AssetFont, ""},
		{"coding", "busy/themes/coding", AssetTheme, ""},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if path := got[2].DevicePath(); path != "/ext/apps_assets/shared/images/logo.image" {
		t.Fatalf("stock path %q", path)
	}
}

func TestAssetsDiscoverMissingDirectories(t *testing.T) {
	d := newFakeDevice(t)
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("path") != "/ext" {
			t.Errorf("requested absent directory %s", r.URL)
		}
		writeJSON(w, 200, StorageList{List: []StorageEntry{}})
		return true
	}
	got, err := d.client(t, Config{}).AssetsDiscover(t.Context())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAssetsDiscoverListErrors(t *testing.T) {
	for _, status := range []int{400, 403, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			d := newFakeDevice(t)
			d.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Query().Get("path") == "/ext" {
					writeJSON(w, 200, StorageList{List: []StorageEntry{{Type: StorageDir, Name: "user_assets"}}})
				} else {
					http.Error(w, "cannot list", status)
				}
				return true
			}
			_, err := d.client(t, Config{}).AssetsDiscover(t.Context())
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
				t.Fatalf("got %v, want HTTP %d", err, status)
			}
		})
	}
}

func TestAssetsCopy(t *testing.T) {
	data := []byte{0, 0xff, 0x80, 0, 1}
	d := newFakeDevice(t)
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/storage/read":
			w.Write(data)
		case "/api/assets/upload":
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, data) || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Errorf("upload %x, headers %v, error %v", got, r.Header, err)
			}
		default:
			return false
		}
		return true
	}
	c := d.client(t, Config{})
	src := Asset{"sounds/alert", "sounds/alert.wav", AssetSound, "draw_tool"}
	got, err := c.AssetsCopy(t.Context(), src, "my.app")
	want := src
	want.ApplicationName = "my.app"
	if err != nil || got != want {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	if again, err := c.AssetsCopy(t.Context(), got, "my.app"); err != nil || again != got {
		t.Fatalf("copy to owner: %+v, %v", again, err)
	}
	paths := []string{
		"GET /api/version",
		"GET /api/storage/read?path=%2Fext%2Fuser_assets%2Fdraw_tool%2Fsounds%2Falert.wav",
		"POST /api/assets/upload?application_name=my.app&file=sounds%2Falert.wav",
	}
	if !slices.Equal(d.paths(), paths) {
		t.Fatalf("requests %v", d.paths())
	}
}

func TestAssetsCopyRejectsUnsafeInput(t *testing.T) {
	d := newFakeDevice(t)
	c := d.client(t, Config{})
	for _, app := range []string{"", ".", "..", "a/b", "bad\\app", "a\x00b", strings.Repeat("a", 64)} {
		src := Asset{"dot", "dot.png", AssetImage, app}
		if _, err := c.AssetsCopy(t.Context(), src, "dst"); err == nil {
			t.Errorf("accepted source %q", app)
		}
		src.ApplicationName = "src"
		if _, err := c.AssetsCopy(t.Context(), src, app); err == nil {
			t.Errorf("accepted destination %q", app)
		}
	}
	for _, ref := range []string{"", "/dot.png", "../dot.png", "a/./dot.png", "a//dot.png", "a\\dot.png", "x%2fdot.png", "x\x00.png", "a..b.png", "theme.json", "sound.wav", strings.Repeat("a", 61) + ".png"} {
		if _, err := c.AssetsCopy(t.Context(), Asset{"dot", ref, AssetImage, "src"}, "dst"); err == nil {
			t.Errorf("accepted reference %q", ref)
		}
	}
	if len(d.paths()) != 0 {
		t.Fatalf("unexpected requests %v", d.paths())
	}
}

func TestAssetsCopyErrors(t *testing.T) {
	for _, fail := range []string{"/api/storage/read", "/api/assets/upload"} {
		t.Run(fail, func(t *testing.T) {
			d := newFakeDevice(t)
			d.handle = func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case fail:
					http.Error(w, "failed", http.StatusForbidden)
				case "/api/storage/read":
					w.Write([]byte("data"))
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
				return true
			}
			got, err := d.client(t, Config{}).AssetsCopy(t.Context(), Asset{"dot", "dot.png", AssetImage, "src"}, "dst")
			var httpErr *HTTPError
			if got != (Asset{}) || !errors.As(err, &httpErr) || httpErr.StatusCode != 403 {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
