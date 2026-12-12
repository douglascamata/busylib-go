package busybar

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

// TextMetrics describes a single line in pixels. Width includes letter spacing.
// Top is the offset from a top-left text anchor to the first row of the glyphs.
// Height runs from that row to the baseline. Descenders can extend below it.
type TextMetrics struct {
	Width, Top, Height int
}

// MeasureText uses the BUSY Bar font maps described in fontmaps/README.md.
// As in busylib-ts, characters outside the font's range contribute nothing.
// Gaps within the range use the map's fallback metrics.
func MeasureText(text string, font Font) (TextMetrics, error) {
	maps, err := deviceFonts()
	if err != nil {
		return TextMetrics{}, err
	}
	f, ok := maps[font]
	if !ok {
		return TextMetrics{}, fmt.Errorf("busybar: unknown font %q", font)
	}
	var m TextMetrics
	for _, r := range text {
		advance, top, height := f.glyph(r)
		m.Width += advance
		// Some global glyphs report a top below the baseline. Reserve the
		// font's ascent so a column still leaves space for that line.
		if top >= f.Ascent {
			top = 0
		}
		if height > 0 && (m.Height == 0 || top < m.Top) {
			m.Top, m.Height = top, f.Ascent-top
		}
	}
	return m, nil
}

//go:embed fontmaps/*.json
var fontData embed.FS

type fontMap struct {
	Ascent              int
	FirstCode, LastCode rune
	Fallback            [3]int
	Runs                []int
}

// The SDK stores each run as a gap, length, advance, top and glyph height.
// Decode the first two fields into inclusive bounds once for binary search.
var deviceFonts = sync.OnceValues(func() (map[Font]*fontMap, error) {
	var data struct{ Fonts map[Font]*fontMap }
	entries, err := fontData.ReadDir("fontmaps")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		b, err := fontData.ReadFile("fontmaps/" + entry.Name())
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &data); err != nil {
			return nil, err
		}
	}
	for _, f := range data.Fonts {
		end := int(f.FirstCode)
		for i := 0; i < len(f.Runs); i += 5 {
			f.Runs[i] += end
			f.Runs[i+1] += f.Runs[i]
			end = f.Runs[i+1]
		}
	}
	return data.Fonts, nil
})

func (f *fontMap) glyph(r rune) (advance, top, height int) {
	if r < f.FirstCode || r > f.LastCode {
		return 0, 0, 0
	}
	i := 5 * sort.Search(len(f.Runs)/5, func(i int) bool { return f.Runs[i*5+1] >= int(r) })
	if i == len(f.Runs) || f.Runs[i] > int(r) {
		return f.Fallback[0], f.Fallback[1], f.Fallback[2]
	}
	return f.Runs[i+2], f.Runs[i+3], f.Runs[i+4]
}
