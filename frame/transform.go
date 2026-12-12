package frame

import (
	"fmt"
	"image"
	"image/color"

	"golang.org/x/image/draw"
)

// Bound each output allocation to 64 MiB of RGBA pixels.
const maxPixels = 4096 * 4096

// Scale returns a new, zero-origin image with each pixel repeated factor
// times in both directions. The factor must be positive and the result
// must have at most 4096 × 4096 pixels in total.
func Scale(src *image.RGBA, factor int) (*image.RGBA, error) {
	if src == nil || src.Bounds().Empty() {
		return nil, fmt.Errorf("frame: cannot scale an empty image")
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	// Divide before multiplying so even a very large factor cannot overflow.
	if factor < 1 || w > maxPixels/factor/factor/h {
		return nil, fmt.Errorf("frame: invalid scale factor %d for %dx%d", factor, w, h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w*factor, h*factor))
	draw.NearestNeighbor.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst, nil
}

// Pad centers src in a new, zero-origin image. A nil fill means opaque black.
// Odd margins leave the extra pixel on the right or bottom. The result must
// fit the whole source and have at most 4096 × 4096 pixels in total.
func Pad(src *image.RGBA, width, height int, fill color.Color) (*image.RGBA, error) {
	if src == nil || src.Bounds().Empty() {
		return nil, fmt.Errorf("frame: cannot pad an empty image")
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if width < w || height < h || width > maxPixels/height {
		return nil, fmt.Errorf("frame: invalid padding size %dx%d for %dx%d", width, height, w, h)
	}
	if fill == nil {
		fill = color.Black
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
	offset := image.Pt((width-w)/2, (height-h)/2)
	draw.Copy(dst, offset, src, src.Bounds(), draw.Src, nil)
	return dst, nil
}
