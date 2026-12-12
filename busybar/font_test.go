package busybar_test

import (
	"testing"

	"github.com/douglascamata/busylib-go/busybar"
)

func TestMeasureText(t *testing.T) {
	// Reference advances and layout boxes from busylib-ts e48e4d9.
	for _, tc := range []struct {
		font               busybar.Font
		text               string
		width, top, height int
	}{
		{busybar.FontTiny, "Wi", 8, 1, 4},
		{busybar.FontSmall, "Wi", 8, 2, 5},
		{busybar.FontNormal, "Wi", 12, 2, 7},
		{busybar.FontCondensed, "Wi", 12, 2, 7},
		{busybar.FontBold, "Wi", 16, 2, 7},
		{busybar.FontLarge, "Wi", 14, 2, 9},
		{busybar.FontExtraLarge, "Wi", 14, 2, 10},
		{busybar.FontSuperscript, "Wi", 12, 2, 7},
		{busybar.FontGlobal, "Wi", 10, 1, 7},
		{busybar.FontSmall, "ЙЁg", 14, 0, 7},
		{busybar.FontSmall, "é é", 10, 3, 4},
		{busybar.FontSmall, "東京", 6, 3, 4},   // map fallback
		{busybar.FontGlobal, "東京", 20, 0, 8}, // reserve the ascent
		{busybar.FontTiny, "é🙂", 0, 0, 0},    // outside the range
		{busybar.FontBold, "", 0, 0, 0},
	} {
		got, err := busybar.MeasureText(tc.text, tc.font)
		want := busybar.TextMetrics{Width: tc.width, Top: tc.top, Height: tc.height}
		if err != nil || got != want {
			t.Errorf("MeasureText(%q, %q) = %+v, %v, want %+v", tc.text, tc.font, got, err, want)
		}
	}
	if _, err := busybar.MeasureText("", "missing"); err == nil {
		t.Fatal("accepted unknown font")
	}
}
