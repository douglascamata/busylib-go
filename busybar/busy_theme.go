package busybar

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"path"
	"regexp"
	"strings"

	"github.com/douglascamata/busylib-go/frame"
)

const (
	busyThemesDir      = "/ext/apps_assets/busy/themes"
	busyThemeUserOrder = 1000
)

var (
	busyThemeName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	busyThemeFile = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.~-]*\.(png|anim)$`)
)

// BusyTheme describes a custom Draw Tool theme. Use StorageRead with
// BackgroundPath to download the original file.
type BusyTheme struct {
	Name           string `json:"-"`
	BackgroundPath string `json:"bg_path"`
	Order          int    `json:"order"`
}

// BusyThemeCreate installs a 72x16 PNG or prepared .anim file. It returns
// the actual name, adding _2, _3, etc. for reserved or occupied names.
// Serialize theme edits per bar. No profile or running timer is changed.
func (c *Client) BusyThemeCreate(ctx context.Context, name, file string, data []byte) (*BusyTheme, error) {
	if err := validateBusyThemeUpload(name, file, data); err != nil {
		return nil, err
	}
	taken, err := c.busyThemeEntries(ctx, busyThemesDir)
	if err != nil {
		return nil, err
	}
	taken["busy"] = StorageDir
	base := name
	for n := 2; taken[strings.ToLower(name)] != ""; n++ {
		name = fmt.Sprintf("%s_%d", base, n)
		if len(name) > 64 {
			return nil, errors.New("busybar: theme name too long to add a suffix")
		}
	}
	dir := busyThemesDir + "/" + name
	if err := c.StorageMkdir(ctx, dir); err != nil {
		return nil, err
	}
	// The firmware also accepts mkdir on an existing directory.
	files, err := c.busyThemeEntries(ctx, dir)
	if err != nil {
		return nil, err
	}
	if len(files) != 0 {
		return nil, fmt.Errorf("busybar: theme directory %q is not empty", dir)
	}
	state := &busyThemeState{theme: BusyTheme{Name: name, Order: busyThemeUserOrder}, files: files}
	return c.writeBusyTheme(ctx, state, file, data)
}

// BusyThemeGet reads a custom theme's configuration and checks that its
// background is a file in the same directory. It excludes stock themes.
func (c *Client) BusyThemeGet(ctx context.Context, name string) (*BusyTheme, error) {
	state, err := c.readBusyTheme(ctx, name)
	if err != nil {
		return nil, err
	}
	return &state.theme, nil
}

// BusyThemeReplace changes a custom theme's background without changing
// its name or editing profiles. Previous files are kept for recovery.
func (c *Client) BusyThemeReplace(ctx context.Context, name, file string, data []byte) (*BusyTheme, error) {
	if err := validateBusyThemeUpload(name, file, data); err != nil {
		return nil, err
	}
	state, err := c.readBusyTheme(ctx, name)
	if err != nil {
		return nil, err
	}
	return c.writeBusyTheme(ctx, state, file, data)
}

// BusyThemeSelect checks a custom theme and selects it for future sessions
// in one profile. The running session and the other profile are unchanged.
func (c *Client) BusyThemeSelect(ctx context.Context, slot BusyProfileSlot, name string) error {
	if slot != BusySlotBusy && slot != BusySlotCustom {
		return fmt.Errorf("busybar: invalid theme profile slot %q", slot)
	}
	if _, err := c.BusyThemeGet(ctx, name); err != nil {
		return err
	}
	_, err := c.BusyProfileUpdate(ctx, slot, func(p *BusyProfile) error {
		p.BusyBarSettings.Theme = name
		return nil
	})
	return err
}

type busyThemeEntries map[string]StorageEntryType

func (c *Client) busyThemeEntries(ctx context.Context, dir string) (busyThemeEntries, error) {
	list, err := c.StorageListGet(ctx, dir)
	if err != nil {
		return nil, err
	}
	if list.List == nil {
		return nil, fmt.Errorf("busybar: missing file list for %q", dir)
	}
	entries := make(busyThemeEntries, len(list.List))
	for _, entry := range list.List {
		if entry.Type != StorageFile && entry.Type != StorageDir {
			return nil, fmt.Errorf("busybar: invalid theme entry %q", entry.Name)
		}
		entries[strings.ToLower(entry.Name)] = entry.Type
	}
	return entries, nil
}

type busyThemeState struct {
	theme    BusyTheme
	files    busyThemeEntries
	original []byte
}

func (c *Client) readBusyTheme(ctx context.Context, name string) (*busyThemeState, error) {
	if !busyThemeName.MatchString(name) || strings.EqualFold(name, "busy") {
		return nil, fmt.Errorf("busybar: invalid custom theme name %q", name)
	}
	dir := busyThemesDir + "/" + name
	files, err := c.busyThemeEntries(ctx, dir)
	if err != nil {
		return nil, err
	}
	if files["theme.json"] != StorageFile {
		return nil, fmt.Errorf("busybar: missing theme.json in %q", dir)
	}
	config, err := c.StorageRead(ctx, dir+"/theme.json")
	if err != nil {
		return nil, err
	}
	theme := BusyTheme{Name: name}
	if err := json.Unmarshal(config, &theme); err != nil {
		return nil, fmt.Errorf("busybar: read theme %q: %w", name, err)
	}
	file, local := strings.CutPrefix(theme.BackgroundPath, dir+"/")
	if theme.Order != busyThemeUserOrder || !local || !busyThemeFile.MatchString(file) || files[strings.ToLower(file)] != StorageFile {
		return nil, fmt.Errorf("busybar: %q is not a complete custom theme", name)
	}
	return &busyThemeState{theme: theme, files: files, original: config}, nil
}

// A running animation can keep its file open. Never overwrite any existing
// file, including the remains of an interrupted upload.
func (files busyThemeEntries) free(file string) string {
	ext := path.Ext(file)
	base := strings.TrimSuffix(file, ext)
	for n := 1; files[strings.ToLower(file)] != ""; n++ {
		file = fmt.Sprintf("%s~%d%s", base, n, ext)
	}
	return file
}

func (s *busyThemeState) config() ([]byte, error) {
	if s.original == nil {
		return json.Marshal(s.theme)
	}
	// Preserve extension fields, including numbers too large for float64.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(s.original, &fields); err != nil {
		return nil, err
	}
	background, err := json.Marshal(s.theme.BackgroundPath)
	if err != nil {
		return nil, err
	}
	fields["bg_path"] = background
	return json.Marshal(fields)
}

func (c *Client) writeBusyTheme(ctx context.Context, state *busyThemeState, file string, data []byte) (*BusyTheme, error) {
	theme := &state.theme
	dir := busyThemesDir + "/" + theme.Name + "/"
	theme.BackgroundPath = dir + state.files.free(file)
	if len(theme.BackgroundPath) >= 256 {
		return nil, errors.New("busybar: theme background path too long")
	}
	config, err := state.config()
	if err != nil {
		return nil, err
	}
	if err := c.StorageWrite(ctx, theme.BackgroundPath, data); err != nil {
		return nil, fmt.Errorf("busybar: upload %q: %w", theme.BackgroundPath, err)
	}
	// Firmware truncates the target at the start of a write. Rename also
	// deletes the destination before copying, so keep a separate backup.
	old := state.original
	backup := dir + state.files.free("theme.json")
	if old != nil {
		if err := c.StorageWrite(ctx, backup, old); err != nil {
			return nil, fmt.Errorf("busybar: back up theme to %q: %w", backup, err)
		}
	}
	if err := c.StorageWrite(ctx, dir+"theme.json", config); err != nil {
		if old != nil {
			if restore := c.StorageWrite(ctx, dir+"theme.json", old); restore != nil {
				return nil, fmt.Errorf("busybar: publish theme: %w; restore failed: %w (backup %q)", err, restore, backup)
			}
		}
		return nil, fmt.Errorf("busybar: publish %q: %w", theme.Name, err)
	}
	return theme, nil
}

func validateBusyThemeUpload(name, file string, data []byte) error {
	if !busyThemeName.MatchString(name) || !busyThemeFile.MatchString(file) || len(busyThemesDir)+len(name)+len(file)+2 >= 256 {
		return fmt.Errorf("busybar: invalid theme name %q or background file %q", name, file)
	}
	width, height := frame.Dimensions(frame.Front)
	if path.Ext(file) == ".png" {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != width || cfg.Height != height {
			return errors.New("busybar: theme needs a 72x16 PNG")
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("busybar: decode theme PNG: %w", err)
		}
		return nil
	}
	// Draw Tool seq2anim.ts. Check the header and chunk sizes without
	// decoding the animation frames.
	const header = 34
	if len(data) < header || string(data[:8]) != "bicycle1" || int(data[9]) != width || int(data[10]) != height ||
		data[16] == 0 || binary.LittleEndian.Uint32(data[30:]) == 0 ||
		binary.LittleEndian.Uint32(data[30:]) > binary.LittleEndian.Uint32(data[22:])/5 ||
		uint64(binary.LittleEndian.Uint32(data[18:]))+uint64(binary.LittleEndian.Uint32(data[22:])) != uint64(len(data)-header) {
		return errors.New("busybar: theme needs a prepared 72x16 .anim file")
	}
	return nil
}
