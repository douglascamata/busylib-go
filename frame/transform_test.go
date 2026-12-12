package frame

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestScaleAndPadSubImage(t *testing.T) {
	parent := image.NewRGBA(image.Rect(-5, 0, 5, 10))
	src := parent.SubImage(image.Rect(-2, 3, 0, 5)).(*image.RGBA)
	src.SetRGBA(-2, 3, color.RGBA{R: 10, A: 20})
	src.SetRGBA(-1, 3, color.RGBA{G: 30, A: 40})
	src.SetRGBA(-2, 4, color.RGBA{B: 50, A: 60})

	scaled, err := Scale(src, 3)
	if err != nil {
		t.Fatal(err)
	}
	if scaled.Bounds() != image.Rect(0, 0, 6, 6) {
		t.Fatal(scaled.Bounds())
	}
	for y := range 6 {
		for x := range 6 {
			want := src.RGBAAt(-2+x/3, 3+y/3)
			if got := scaled.RGBAAt(x, y); got != want {
				t.Fatalf("scaled (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}

	fill := color.RGBA{R: 70, A: 80}
	padded, err := Pad(src, 5, 7, fill)
	if err != nil {
		t.Fatal(err)
	}
	if padded.Bounds() != image.Rect(0, 0, 5, 7) {
		t.Fatal(padded.Bounds())
	}
	for y := range 7 {
		for x := range 5 {
			want := fill
			if image.Pt(x, y).In(image.Rect(1, 2, 3, 4)) {
				want = src.RGBAAt(-2+x-1, 3+y-2)
			}
			if got := padded.RGBAAt(x, y); got != want {
				t.Fatalf("padded (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}
}

func TestTransformCopiesAndDefaultFill(t *testing.T) {
	src := ToImage([]byte{1, 2, 3, 255}, 1, 1)
	scaled, err := Scale(src, 1)
	if err != nil {
		t.Fatal(err)
	}
	padded, err := Pad(src, 1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	src.Pix[0] = 9
	if scaled.Pix[0] != 1 || padded.Pix[0] != 1 {
		t.Fatal("same-size transforms must copy the source")
	}
	border, err := Pad(src, 3, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := border.RGBAAt(0, 0); got != (color.RGBA{A: 255}) {
		t.Fatalf("default fill = %v, want opaque black", got)
	}
}

func TestTransformLimits(t *testing.T) {
	for _, src := range []*image.RGBA{nil, {}} {
		if _, err := Scale(src, 2); err == nil {
			t.Error("scaled empty image")
		}
		if _, err := Pad(src, 2, 2, nil); err == nil {
			t.Error("padded empty image")
		}
	}
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for _, factor := range []int{-1, 0, 2049, math.MaxInt} {
		if _, err := Scale(src, factor); err == nil {
			t.Errorf("accepted scale factor %d", factor)
		}
	}
	for _, size := range []image.Point{{1, 2}, {2, 1}, {2, 0}, {4096, 4097}, {math.MaxInt, math.MaxInt}} {
		if _, err := Pad(src, size.X, size.Y, nil); err == nil {
			t.Errorf("accepted padding size %v", size)
		}
	}
}
