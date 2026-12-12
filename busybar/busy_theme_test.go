package busybar

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const themeRoot = "/ext/apps_assets/busy/themes"
const themeDir = themeRoot + "/focus/"

func themePNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 72, 16))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// One black frame in the Draw Tool's bicycle1 container.
func themeAnim() []byte {
	return []byte{
		'b', 'i', 'c', 'y', 'c', 'l', 'e', '1', 0, 72, 16, 0,
		0, 0, 0, 0, 10, 0, 0, 0, 0, 0, 5, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0,
		0, 0, 0, 0, 0,
	}
}

// A nil value represents a directory. Failed uploads leave a truncated file.
func newThemeDevice(t *testing.T, profile BusyProfile, files map[string][]byte, fail func(string) bool) *fakeDevice {
	t.Helper()
	d := newProfileDevice(t, profile, BusySnapshot{})
	profiles := d.handle
	var mu sync.Mutex
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/api/busy/profiles/") {
			if r.Method == http.MethodPut && fail != nil && fail(r.URL.Path) {
				http.Error(w, "profile refused", http.StatusForbidden)
				return true
			}
			return profiles(w, r)
		}
		p := r.URL.Query().Get("path")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/storage/list":
			list := StorageList{List: []StorageEntry{}}
			for name, data := range files {
				if path.Dir(name) == p {
					kind := StorageFile
					if data == nil {
						kind = StorageDir
					}
					list.List = append(list.List, StorageEntry{Name: path.Base(name), Type: kind, Size: int64(len(data))})
				}
			}
			writeJSON(w, 200, list)
		case "POST /api/storage/mkdir":
			files[p] = nil
		case "GET /api/storage/read":
			if files[p] == nil {
				http.Error(w, "missing file", http.StatusBadRequest)
			} else {
				w.Write(files[p])
			}
		case "POST /api/storage/write":
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if fail != nil && fail(p) {
				files[p] = data[:len(data)/2]
				http.Error(w, "interrupted", http.StatusLoopDetected)
			} else {
				files[p] = data
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		return true
	}
	return d
}

func checkThemeFile(t *testing.T, c *Client, file string, want []byte) {
	t.Helper()
	got, err := c.StorageRead(t.Context(), file)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s changed or missing: %v", file, err)
	}
}

func TestBusyThemeLifecycle(t *testing.T) {
	ctx := t.Context()
	pngData := themePNG(t)
	for _, slot := range []BusyProfileSlot{BusySlotBusy, BusySlotCustom} {
		t.Run(string(slot), func(t *testing.T) {
			profile := BusyProfile{ID: testCardID, Title: "Focus", SortOrder: 3,
				TimerSettings:      BusyTimerSettings{Type: BusySimple, TotalTimeMs: 20000},
				BusyBarSettings:    BusyBarSettings{Theme: "busy", TriggerSmartHome: true},
				ProfileTimestampMs: time.Now().Add(time.Minute).UnixMilli(),
			}
			d := newThemeDevice(t, profile, map[string][]byte{}, nil)
			c := d.client(t, Config{})
			created, err := c.BusyThemeCreate(ctx, "focus", "art.png", pngData)
			if err != nil || *created != (BusyTheme{Name: "focus", BackgroundPath: themeDir + "art.png", Order: 1000}) {
				t.Fatalf("create = %+v, %v", created, err)
			}
			checkThemeFile(t, c, created.BackgroundPath, pngData)
			read, err := c.BusyThemeGet(ctx, "focus")
			if err != nil || *read != *created {
				t.Fatalf("read = %+v, %v", read, err)
			}
			if err := c.BusyThemeSelect(ctx, slot, created.Name); err != nil {
				t.Fatal(err)
			}
			profile.ProfileTimestampMs++
			profile.BusyBarSettings.Theme = created.Name
			got, err := c.BusyProfileGet(ctx, slot)
			if err != nil || *got != profile || !slices.Contains(d.paths(), "PUT /api/busy/profiles/"+string(slot)) {
				t.Fatalf("selected profile = %+v, %v; requests %v", got, err, d.paths())
			}
			replaced, err := c.BusyThemeReplace(ctx, "focus", "art.anim", themeAnim())
			if err != nil || replaced.BackgroundPath != themeDir+"art.anim" {
				t.Fatalf("replace = %+v, %v", replaced, err)
			}
			checkThemeFile(t, c, created.BackgroundPath, pngData)
			checkThemeFile(t, c, replaced.BackgroundPath, themeAnim())
			read, err = c.BusyThemeGet(ctx, "focus")
			if err != nil || *read != *replaced {
				t.Fatalf("read replacement = %+v, %v", read, err)
			}
		})
	}
}

func TestBusyThemeCreateAvoidsExistingNames(t *testing.T) {
	ctx := t.Context()
	c := newThemeDevice(t, BusyProfile{}, map[string][]byte{
		themeRoot + "/meeting": nil, themeRoot + "/MEETING_2": []byte("file"),
		themeRoot + "/meeting_3": nil, themeRoot + "/meeting_3/old.png": []byte("orphan"),
	}, nil).client(t, Config{})
	for name, want := range map[string]string{"BUSY": "BUSY_2", "Meeting": "Meeting_4"} {
		got, err := c.BusyThemeCreate(ctx, name, "art.anim", themeAnim())
		if err != nil || got.Name != want {
			t.Fatalf("create %s = %+v, %v", name, got, err)
		}
	}
	checkThemeFile(t, c, themeRoot+"/meeting_3/old.png", []byte("orphan"))
}

func TestBusyThemeInterruptedCreationAndSelection(t *testing.T) {
	ctx := t.Context()
	profile := BusyProfile{ID: testCardID, TimerSettings: BusyTimerSettings{Type: BusyInfinite}, BusyBarSettings: BusyBarSettings{Theme: "busy"}}
	for _, file := range []string{"art.anim", "theme.json"} {
		t.Run(file, func(t *testing.T) {
			c := newThemeDevice(t, profile, map[string][]byte{}, func(p string) bool {
				return p == themeDir+file || p == "/api/busy/profiles/custom"
			}).client(t, Config{})
			if _, err := c.BusyThemeCreate(ctx, "focus", "art.anim", themeAnim()); err == nil {
				t.Fatal("creation succeeded after interruption")
			}
			if _, err := c.BusyThemeGet(ctx, "focus"); err == nil {
				t.Fatal("incomplete theme is visible")
			}
			got, err := c.BusyThemeCreate(ctx, "focus", "art.anim", themeAnim())
			if err != nil || got.Name != "focus_2" {
				t.Fatalf("retry = %+v, %v", got, err)
			}
			var httpErr *HTTPError
			if err := c.BusyThemeSelect(ctx, BusySlotCustom, got.Name); !errors.As(err, &httpErr) || httpErr.StatusCode != 403 {
				t.Fatalf("profile failure = %v", err)
			}
			stored, err := c.BusyProfileGet(ctx, BusySlotCustom)
			if err != nil || *stored != profile {
				t.Fatalf("profile changed: %+v, %v", stored, err)
			}
			checkThemeFile(t, c, got.BackgroundPath, themeAnim())
		})
	}
}

func TestBusyThemeInterruptedReplacement(t *testing.T) {
	ctx := t.Context()
	old := []byte(`{"order":1000,"bg_path":"` + themeDir + `art.anim","extra":true}`)
	for _, failAt := range []string{"art~2.anim", "theme~2.json", "theme.json", "restore"} {
		t.Run(failAt, func(t *testing.T) {
			files := map[string][]byte{
				themeDir + "art.anim": []byte("playing"), themeDir + "ART~1.anim": []byte("other"),
				themeDir + "theme.json": old, themeDir + "theme~1.json": []byte("earlier"),
				themeDir + "notes": []byte("notes"),
			}
			remaining := 1
			target := themeDir + failAt
			if failAt == "restore" {
				remaining = 2
				target = themeDir + "theme.json"
			}
			var writes []string
			c := newThemeDevice(t, BusyProfile{}, files, func(p string) bool {
				writes = append(writes, path.Base(p))
				if p == target && remaining > 0 {
					remaining--
					return true
				}
				return false
			}).client(t, Config{})
			_, err := c.BusyThemeReplace(ctx, "focus", "art.anim", themeAnim())
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != 508 {
				t.Fatalf("interrupted upload error = %v", err)
			}
			if failAt == "restore" {
				backup := themeDir + "theme~2.json"
				if !strings.Contains(err.Error(), backup) {
					t.Fatalf("missing recovery path in %v", err)
				}
				checkThemeFile(t, c, backup, old)
				if err := c.StorageWrite(ctx, themeDir+"theme.json", old); err != nil {
					t.Fatal(err)
				}
			}
			checkThemeFile(t, c, themeDir+"theme.json", old)
			got, err := c.BusyThemeReplace(ctx, "focus", "art.anim", themeAnim())
			if err != nil || got.BackgroundPath != themeDir+"art~3.anim" {
				t.Fatalf("retry = %+v, %v", got, err)
			}
			checkThemeFile(t, c, themeDir+"art.anim", []byte("playing"))
			checkThemeFile(t, c, themeDir+"ART~1.anim", []byte("other"))
			checkThemeFile(t, c, themeDir+"notes", []byte("notes"))
			checkThemeFile(t, c, themeDir+"theme~1.json", []byte("earlier"))
			checkThemeFile(t, c, themeDir+"theme.json", []byte(`{"bg_path":"`+got.BackgroundPath+`","extra":true,"order":1000}`))
			if writes[0] != "art~2.anim" || writes[len(writes)-1] != "theme.json" {
				t.Fatalf("write order = %v", writes)
			}
		})
	}
}

func TestBusyThemeLostPublishResponse(t *testing.T) {
	ctx := t.Context()
	d := newThemeDevice(t, BusyProfile{}, map[string][]byte{}, nil)
	storage := d.handle
	d.handle = func(w http.ResponseWriter, r *http.Request) bool {
		handled := storage(w, r)
		if r.URL.Path == "/api/storage/write" && r.URL.Query().Get("path") == themeDir+"theme.json" {
			// The file reached storage, but the client never received an acknowledgment.
			panic(http.ErrAbortHandler)
		}
		return handled
	}
	c := d.client(t, Config{})
	if _, err := c.BusyThemeCreate(ctx, "focus", "art.anim", themeAnim()); err == nil {
		t.Fatal("expected a lost response")
	}
	got, err := c.BusyThemeGet(ctx, "focus")
	if err != nil || got.BackgroundPath != themeDir+"art.anim" {
		t.Fatalf("read after lost response = %+v, %v", got, err)
	}
	checkThemeFile(t, c, got.BackgroundPath, themeAnim())
}

func TestBusyThemeRejectsUnsafeInput(t *testing.T) {
	ctx := t.Context()
	d := newFakeDevice(t)
	c := d.client(t, Config{})
	for _, name := range []string{"", "..", "../bad", "a/b", "a\\b", "a\x00b", "a%2fb", strings.Repeat("x", 65)} {
		if _, err := c.BusyThemeCreate(ctx, name, "art.anim", themeAnim()); err == nil {
			t.Errorf("accepted name %q", name)
		}
		if _, err := c.BusyThemeGet(ctx, name); err == nil {
			t.Errorf("read name %q", name)
		}
	}
	for _, file := range []string{"../art.anim", "dir/file.anim", "a\\b.anim", "bad%00.anim", ".anim", "image.gif", "theme.json"} {
		if _, err := c.BusyThemeReplace(ctx, "focus", file, themeAnim()); err == nil {
			t.Errorf("accepted file %q", file)
		}
	}
	for file, data := range map[string][]byte{"bad.png": themeAnim(), "short.png": themePNG(t)[:40], "short.anim": themeAnim()[:34], "bad.anim": nil} {
		if _, err := c.BusyThemeCreate(ctx, "focus", file, data); err == nil {
			t.Errorf("accepted bad data for %q", file)
		}
	}
	if err := c.BusyThemeSelect(ctx, "../busy", "focus"); err == nil || len(d.paths()) != 0 {
		t.Fatalf("invalid input reached device: %v", d.paths())
	}
}

func TestBusyThemeRejectsStockAndIncompleteThemes(t *testing.T) {
	for _, config := range []string{
		`{"order":30,"bg_path":"/ext/apps_assets/shared/animations/meeting_72x16.anim"}`,
		`{"order":10,"bg_path":"` + themeDir + `art.anim"}`,
		`{"order":1000,"bg_path":"` + themeDir + `../other/art.anim"}`,
		`{"order":1000,"bg_path":"` + themeDir + `missing.png"}`,
		`{"order":1000,"bg_path":`,
	} {
		d := newThemeDevice(t, BusyProfile{}, map[string][]byte{themeDir + "theme.json": []byte(config), themeDir + "art.anim": themeAnim()}, nil)
		c := d.client(t, Config{})
		if _, err := c.BusyThemeReplace(t.Context(), "focus", "art.anim", themeAnim()); err == nil {
			t.Errorf("replaced %s", config)
		}
		if err := c.BusyThemeSelect(t.Context(), BusySlotBusy, "focus"); err == nil {
			t.Errorf("selected %s", config)
		}
		for _, req := range d.paths() {
			if !strings.HasPrefix(req, "GET /api/storage/") && req != "GET /api/version" {
				t.Errorf("unexpected request %s", req)
			}
		}
	}
}
