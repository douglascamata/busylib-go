package busybar

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// AssetKind identifies a file format group or a BUSY theme directory.
type AssetKind string

const (
	AssetImage     AssetKind = "image"
	AssetAnimation AssetKind = "animation"
	AssetSound     AssetKind = "sound"
	AssetFont      AssetKind = "font"
	AssetTheme     AssetKind = "theme"
)

// Asset describes a file or theme on the bar. ApplicationName is empty for
// stock assets. For uploads, use Reference as Path with that application.
// For shared stock files, use Reference as StockPath. BUSY assets and themes
// are listed for browsing and may not work with the display or audio API.
type Asset struct {
	// Name omits the extension and keeps subdirectories for uploads.
	Name            string
	Reference       string
	Kind            AssetKind
	ApplicationName string
}

const (
	stockRoot  = "/ext/apps_assets"
	uploadRoot = "/ext/user_assets"
)

// DevicePath returns the storage path of a discovered asset.
func (a Asset) DevicePath() string {
	if a.ApplicationName == "" {
		return stockRoot + "/" + a.Reference
	}
	return uploadRoot + "/" + a.ApplicationName + "/" + a.Reference
}

var stockKinds = map[string]AssetKind{
	".image": AssetImage, ".anim": AssetAnimation, ".snd": AssetSound, ".font": AssetFont,
}

var uploadKinds = map[string]AssetKind{
	".image": AssetImage, ".png": AssetImage, ".anim": AssetAnimation, ".snd": AssetSound, ".wav": AssetSound,
}

// AssetsDiscover lists stock assets, BUSY themes and application uploads
// without opening any files. Results are ordered by kind (images, animations,
// sounds, fonts, themes), then name, application and reference.
func (c *Client) AssetsDiscover(ctx context.Context) ([]Asset, error) {
	root, err := c.StorageListGet(ctx, "/ext")
	if err != nil {
		return nil, err
	}
	stock, err := c.assetDirectory(ctx, root, stockRoot)
	if err != nil {
		return nil, err
	}
	assets, err := c.stockAssets(ctx, stock, "shared", "images", "animations", "sounds", "fonts")
	if err != nil {
		return nil, err
	}
	busy, err := c.stockAssets(ctx, stock, "busy", "images", "animations", "sounds", "themes")
	if err != nil {
		return nil, err
	}
	assets = append(assets, busy...)
	uploads, err := c.assetDirectory(ctx, root, uploadRoot)
	if err != nil {
		return nil, err
	}
	for _, app := range uploads.List {
		if app.Type != StorageDir || !validAssetApp(app.Name) {
			continue
		}
		files, err := c.uploadedAssets(ctx, app.Name, "")
		if err != nil {
			return nil, err
		}
		assets = append(assets, files...)
	}
	order := []AssetKind{AssetImage, AssetAnimation, AssetSound, AssetFont, AssetTheme}
	slices.SortFunc(assets, func(a, b Asset) int {
		return cmp.Or(
			cmp.Compare(slices.Index(order, a.Kind), slices.Index(order, b.Kind)),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.ApplicationName, b.ApplicationName),
			cmp.Compare(a.Reference, b.Reference),
		)
	})
	return assets, nil
}

// Firmware returns the same 400 for missing directories and other failures.
// Only skip directories absent from a successful parent listing.
func (c *Client) assetDirectory(ctx context.Context, parent *StorageList, dir string) (*StorageList, error) {
	for _, entry := range parent.List {
		if entry.Type == StorageDir && entry.Name == path.Base(dir) {
			return c.StorageListGet(ctx, dir)
		}
	}
	return &StorageList{}, nil
}

func (c *Client) stockAssets(ctx context.Context, stock *StorageList, group string, folders ...string) ([]Asset, error) {
	parent, err := c.assetDirectory(ctx, stock, stockRoot+"/"+group)
	if err != nil {
		return nil, err
	}
	var assets []Asset
	for _, folder := range folders {
		dir := group + "/" + folder
		list, err := c.assetDirectory(ctx, parent, stockRoot+"/"+dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range list.List {
			if !validAssetName(entry.Name) {
				continue
			}
			ref := dir + "/" + entry.Name
			if folder == "themes" {
				if entry.Type == StorageDir {
					assets = append(assets, Asset{Name: entry.Name, Reference: ref, Kind: AssetTheme})
				}
				continue
			}
			ext := path.Ext(entry.Name)
			if kind, ok := stockKinds[ext]; ok && entry.Type == StorageFile {
				assets = append(assets, Asset{Name: strings.TrimSuffix(entry.Name, ext), Reference: ref, Kind: kind})
			}
		}
	}
	return assets, nil
}

func (c *Client) uploadedAssets(ctx context.Context, app, prefix string) ([]Asset, error) {
	dir := uploadRoot + "/" + app
	if prefix != "" {
		dir += "/" + prefix
		prefix += "/"
	}
	list, err := c.StorageListGet(ctx, dir)
	if err != nil {
		return nil, err
	}
	var assets []Asset
	for _, entry := range list.List {
		ref := prefix + entry.Name
		if strings.Contains(entry.Name, "/") || !validUploadPath(ref) {
			continue
		}
		switch entry.Type {
		case StorageDir:
			children, err := c.uploadedAssets(ctx, app, ref)
			if err != nil {
				return nil, err
			}
			assets = append(assets, children...)
		case StorageFile:
			ext := path.Ext(ref)
			if kind, ok := uploadKinds[ext]; ok {
				assets = append(assets, Asset{Name: strings.TrimSuffix(ref, ext), Reference: ref, Kind: kind, ApplicationName: app})
			}
		}
	}
	return assets, nil
}

var assetNamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func validAssetName(name string) bool {
	return name != "." && name != ".." && assetNamePattern.MatchString(name)
}

func validAssetApp(name string) bool {
	return len(name) <= 63 && validAssetName(name)
}

// Match the firmware's upload limits and reject empty or relative components.
func validUploadPath(ref string) bool {
	if len(ref) > 64 || strings.Contains(ref, "..") {
		return false
	}
	for name := range strings.SplitSeq(ref, "/") {
		if !validAssetName(name) {
			return false
		}
	}
	return true
}

// AssetsCopy copies an upload byte for byte to the same relative path in
// applicationName, replacing any existing file there. Copying to the owner
// makes no requests. Stock assets cannot be copied.
func (c *Client) AssetsCopy(ctx context.Context, asset Asset, applicationName string) (Asset, error) {
	if !validAssetApp(asset.ApplicationName) || !validAssetApp(applicationName) {
		return Asset{}, errors.New("busybar: asset copy requires valid source and destination applications")
	}
	ref := asset.Reference
	kind, ok := uploadKinds[path.Ext(ref)]
	if !ok || kind != asset.Kind || !validUploadPath(ref) {
		return Asset{}, fmt.Errorf("busybar: invalid upload reference %q for %s", ref, asset.Kind)
	}
	if asset.ApplicationName == applicationName {
		return asset, nil
	}
	data, err := c.StorageRead(ctx, asset.DevicePath())
	if err != nil {
		return Asset{}, err
	}
	if err := c.AssetsUpload(ctx, AssetsUploadParams{ApplicationName: applicationName, File: ref, Data: data}); err != nil {
		return Asset{}, err
	}
	asset.ApplicationName = applicationName
	return asset, nil
}
