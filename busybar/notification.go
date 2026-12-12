// Layouts and stock assets follow busylib-py 2.6.1 (MIT, Flipper Devices).
package busybar

import (
	"context"
	"fmt"
)

const (
	NotificationPriorityDefault = 50
	// NotificationPriorityInterrupt retains the legacy high priority. Firmware
	// 1.6.2-rc rejects all draws during BUSY or CUSTOM work, rest or pause.
	NotificationPriorityInterrupt = 91
)

// NotificationOptions controls a one- or two-line notification. Colors use #RRGGBBAA.
type NotificationOptions struct {
	Line2 string
	// Icon is check, error, info, low_battery, clock, hourglass, start, or setup.
	Icon string
	// CustomIcon selects an uploaded or shared icon. Do not combine it with Icon.
	CustomIcon *NotificationIcon
	// Font defaults to small and applies to both lines unless Line2Font is set.
	// Large and extra_large support one line only.
	Font Font
	// Line2Font overrides the second line's font. Empty uses Font.
	Line2Font  Font
	Color      string
	Line2Color string
	// BackgroundColor requires device API 24.3.0 or newer.
	BackgroundColor string
	// Duration is in seconds. Zero leaves the notification until cleared.
	Duration int
	// Priority defaults to 50; valid explicit values are 1–100.
	Priority int
	// ApplicationName defaults to busylib; use it with Client.DisplayClear.
	ApplicationName string
	// Sound is event, reminder, or volume. Only Notify plays it.
	Sound string
	// CustomSound selects an uploaded or shared sound. Do not combine it with Sound.
	CustomSound *NotificationAsset
}

type stockIcon struct {
	path  string
	width int
}

var icons = map[string]stockIcon{
	"check":       {"shared/images/checkmark_front_8x8.image", 8},
	"error":       {"shared/images/error_front_8x8.image", 8},
	"info":        {"shared/images/info_front_8x8.image", 8},
	"low_battery": {"shared/images/low_battery_front_8x8.image", 8},
	"clock":       {"shared/images/clock_5x5.image", 5},
	"hourglass":   {"shared/images/hourglass_5x5.image", 5},
	"start":       {"shared/images/start_11x11.image", 11},
	"setup":       {"shared/images/setup_11x11.image", 11},
}

var sounds = map[string]string{
	"event":    "shared/sounds/calendar_event_starts.snd",
	"reminder": "shared/sounds/calendar_reminder_ends.snd",
	"volume":   "shared/sounds/volume_change.snd",
}

type fontLayout struct {
	singleY, topY, bottomY int
	twoLines               bool
}

// These offsets were calibrated on hardware by busylib-py. Some glyph boxes
// intentionally extend past the anchor: normal/bold use -1 and 17 for two lines.
var fonts = map[Font]fontLayout{
	FontTiny:       {8, 1, 15, true},
	FontSmall:      {7, 0, 17, true},
	FontNormal:     {7, -1, 17, true},
	FontCondensed:  {7, -1, 17, true},
	FontBold:       {7, -1, 17, true},
	FontLarge:      {7, 0, 0, false},
	FontExtraLarge: {8, 0, 0, false},
}

// BuildNotification returns display elements without contacting a device. Callers can edit
// the returned elements or send them with Client.DisplayDraw. Lines scroll
// when their measured width exceeds the space beside the icon.
func BuildNotification(text string, opts NotificationOptions) (DisplayDrawParams, error) {
	if opts.Font == "" {
		opts.Font = FontSmall
	}
	if opts.Line2Font == "" {
		opts.Line2Font = opts.Font
	}
	for _, font := range []Font{opts.Font, opts.Line2Font} {
		layout, ok := fonts[font]
		if !ok {
			return DisplayDrawParams{}, fmt.Errorf("notification: unsupported font %q", font)
		}
		if opts.Line2 != "" && !layout.twoLines {
			return DisplayDrawParams{}, fmt.Errorf("notification: font %q does not fit two lines", font)
		}
	}
	layout := fonts[opts.Font]
	if opts.Duration < 0 {
		return DisplayDrawParams{}, fmt.Errorf("notification: duration must not be negative")
	}
	if opts.Priority == 0 {
		opts.Priority = NotificationPriorityDefault
	}
	if opts.Priority < 1 || opts.Priority > 100 {
		return DisplayDrawParams{}, fmt.Errorf("notification: priority must be between 1 and 100")
	}
	if opts.ApplicationName == "" {
		opts.ApplicationName = "busylib"
	}
	params := DisplayDrawParams{ApplicationName: opts.ApplicationName, Priority: opts.Priority}
	if opts.BackgroundColor != "" {
		params.Elements = append(params.Elements, RectangleElement{
			ElementBase: ElementBase{ID: "0", Display: DisplayFront, Timeout: opts.Duration},
			Width:       72, Height: 16, Fill: FillSolid, FillColors: []string{opts.BackgroundColor}, BorderWidth: new(0),
		})
	}
	x := 2
	if opts.Icon != "" && opts.CustomIcon != nil {
		return DisplayDrawParams{}, fmt.Errorf("notification: select either Icon or CustomIcon")
	}
	var icon *NotificationIcon
	if opts.CustomIcon != nil {
		icon = opts.CustomIcon
	} else if opts.Icon != "" {
		stock, ok := icons[opts.Icon]
		if !ok {
			return DisplayDrawParams{}, fmt.Errorf("notification: unknown icon %q", opts.Icon)
		}
		icon = &NotificationIcon{Asset: NotificationAsset{StockPath: stock.path}, Width: stock.width, Height: stock.width}
	}
	if icon != nil {
		if err := icon.validate(); err != nil {
			return DisplayDrawParams{}, err
		}
		x = icon.Width + 2
		params.Elements = append(params.Elements, ImageElement{
			ElementBase: ElementBase{ID: "10", Display: DisplayFront, Y: 8, Align: AlignMidLeft, Timeout: opts.Duration},
			Path:        icon.Asset.Path,
			StockPath:   icon.Asset.StockPath,
		})
	}
	type textLine struct {
		id, text, color string
		font            Font
		y               int
		align           Align
	}
	lines := []textLine{
		{"11", text, opts.Color, opts.Font, layout.singleY, AlignMidLeft},
	}
	if opts.Line2 != "" {
		lines[0].y, lines[0].align = layout.topY, AlignTopLeft
		lines = append(lines, textLine{"12", opts.Line2, opts.Line2Color, opts.Line2Font, fonts[opts.Line2Font].bottomY, AlignBottomLeft})
	}
	for _, line := range lines {
		element := TextElement{
			ElementBase: ElementBase{ID: line.id, X: x, Y: line.y, Display: DisplayFront, Align: line.align, Timeout: opts.Duration},
			Text:        line.text, Font: line.font, Color: line.color,
		}
		available := 72 - x
		metrics, err := MeasureText(line.text, line.font)
		if err != nil {
			return DisplayDrawParams{}, err
		}
		if metrics.Width > available {
			element.Width, element.ScrollRate = available, 1200
		}
		params.Elements = append(params.Elements, element)
	}
	return params, nil
}

// Notify draws the message, then plays the optional sound with the same
// application name. If drawing fails, sound is not played. A sound error can
// occur after a successful draw. For example, firmware 1.6.2-rc returns
// HTTP 404 for a missing audio file and leaves the notification on screen.
func (c *Client) Notify(ctx context.Context, text string, opts NotificationOptions) error {
	if opts.Sound != "" && opts.CustomSound != nil {
		return fmt.Errorf("notification: select either Sound or CustomSound")
	}
	var sound NotificationAsset
	if opts.CustomSound != nil {
		sound = *opts.CustomSound
		if err := sound.validate("sounds"); err != nil {
			return err
		}
	} else if opts.Sound != "" {
		path, ok := sounds[opts.Sound]
		if !ok {
			return fmt.Errorf("notification: unknown sound %q", opts.Sound)
		}
		sound.StockPath = path
	}
	params, err := BuildNotification(text, opts)
	if err != nil {
		return err
	}
	if opts.BackgroundColor != "" {
		version := c.APISemver()
		if version == "" {
			info, err := c.SystemVersionGet(ctx)
			if err != nil {
				return err
			}
			version = info.APISemver
		}
		var major, minor, patch int
		if _, err := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); err != nil {
			return fmt.Errorf("notification: invalid device API version %q: %w", version, err)
		}
		if major < 24 || (major == 24 && minor < 3) {
			return fmt.Errorf("notification: background color requires API 24.3.0; device reports %s", version)
		}
	}
	if err := c.DisplayDraw(ctx, params); err != nil {
		return err
	}
	if sound.Path != "" || sound.StockPath != "" {
		return c.AudioPlay(ctx, AudioPlayParams{ApplicationName: params.ApplicationName, Path: sound.Path, StockPath: sound.StockPath})
	}
	return nil
}
