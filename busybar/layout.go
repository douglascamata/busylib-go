package busybar

import (
	"fmt"
	"image"

	"github.com/douglascamata/busylib-go/frame"
)

// LayoutKind controls how a container places its children.
type LayoutKind string

const (
	LayoutRow    LayoutKind = "row"    // Left to right.
	LayoutColumn LayoutKind = "column" // Top to bottom.
	LayoutStack  LayoutKind = "stack"  // Overlap in draw order, last on top.
)

// Padding reserves pixels inside the edges of a layout container.
type Padding struct{ Top, Right, Bottom, Left int }

// Layout is either a container with a Kind and Children or a single Element.
// Align defaults to top left. It positions the group along a row or column
// and each child across it. A stack aligns each child independently.
// Gap adds pixels between consecutive children in a row or column.
//
// A root container defaults to the front panel size. Nested containers fit
// their children and padding. Set Width or Height to override either size.
// Overflow starts at the top or left and is not clipped.
//
// Supply elements as values. Text uses its font metrics and any scroll width.
// Rectangles use their own dimensions. For images, animations and countdowns,
// set Width and Height on the layout because the device renders those assets.
type Layout struct {
	Kind          LayoutKind
	Align         Align
	Gap           int
	Padding       Padding
	Width, Height int
	Children      []Layout
	Element       Element
}

// Elements returns a flat list for DisplayDrawParams.Elements. It replaces
// X, Y and Align with absolute top-left anchors, leaving the input unchanged.
func (l Layout) Elements() ([]Element, error) {
	if l.Kind != "" {
		w, h := frame.Dimensions(frame.Front)
		if l.Width == 0 {
			l.Width = w
		}
		if l.Height == 0 {
			l.Height = h
		}
	}
	box, err := l.measure()
	if err != nil {
		return nil, err
	}
	return box.appendTo(nil, image.Point{}), nil
}

// Each offset is relative to the parent until the final walk.
type layoutBox struct {
	size, offset image.Point
	children     []layoutBox
	draw         func(image.Point) Element
}

func (b layoutBox) appendTo(out []Element, origin image.Point) []Element {
	origin = origin.Add(b.offset)
	if b.draw != nil {
		return append(out, b.draw(origin))
	}
	for _, child := range b.children {
		out = child.appendTo(out, origin)
	}
	return out
}

var layoutAlignments = map[Align]image.Point{
	"": {}, AlignTopLeft: {}, AlignTopMid: {1, 0}, AlignTopRight: {2, 0},
	AlignMidLeft: {0, 1}, AlignCenter: {1, 1}, AlignMidRight: {2, 1},
	AlignBottomLeft: {0, 2}, AlignBottomMid: {1, 2}, AlignBottomRight: {2, 2},
}

func (l Layout) measure() (layoutBox, error) {
	p := l.Padding
	if min(l.Width, l.Height, l.Gap, p.Top, p.Right, p.Bottom, p.Left) < 0 {
		return layoutBox{}, fmt.Errorf("layout: dimensions, gap and padding must be non-negative")
	}
	if l.Kind == "" {
		if len(l.Children) != 0 || l.Gap != 0 || p != (Padding{}) || l.Align != "" {
			return layoutBox{}, fmt.Errorf("layout: container options require a kind")
		}
		return l.measureElement()
	}
	align, ok := layoutAlignments[l.Align]
	if !ok || (l.Kind != LayoutRow && l.Kind != LayoutColumn && l.Kind != LayoutStack) {
		return layoutBox{}, fmt.Errorf("layout: invalid kind %q or alignment %q", l.Kind, l.Align)
	}
	if l.Element != nil || (l.Kind == LayoutStack && l.Gap != 0) {
		return layoutBox{}, fmt.Errorf("layout: invalid element or gap on %s", l.Kind)
	}

	box := layoutBox{children: make([]layoutBox, len(l.Children))}
	var content image.Point
	for i, child := range l.Children {
		b, err := child.measure()
		if err != nil {
			return layoutBox{}, fmt.Errorf("%s child %d: %w", l.Kind, i, err)
		}
		if i > 0 {
			switch l.Kind {
			case LayoutRow:
				b.offset.X = content.X + l.Gap
			case LayoutColumn:
				b.offset.Y = content.Y + l.Gap
			}
		}
		content.X = max(content.X, b.offset.X+b.size.X)
		content.Y = max(content.Y, b.offset.Y+b.size.Y)
		box.children[i] = b
	}

	pad := image.Pt(p.Left+p.Right, p.Top+p.Bottom)
	box.size = content.Add(pad)
	if l.Width > 0 {
		box.size.X = l.Width
	}
	if l.Height > 0 {
		box.size.Y = l.Height
	}
	inner := box.size.Sub(pad)
	for i := range box.children {
		b := &box.children[i]
		used := b.size
		if l.Kind == LayoutRow {
			used.X = content.X
		}
		if l.Kind == LayoutColumn {
			used.Y = content.Y
		}
		free := inner.Sub(used)
		b.offset.X += p.Left + max(0, free.X)*align.X/2
		b.offset.Y += p.Top + max(0, free.Y)*align.Y/2
	}
	return box, nil
}

func (l Layout) measureElement() (layoutBox, error) {
	box := layoutBox{size: image.Pt(l.Width, l.Height)}
	switch e := l.Element.(type) {
	case TextElement:
		m, err := MeasureText(e.Text, e.Font)
		if err != nil {
			return layoutBox{}, err
		}
		if e.Width < 0 {
			return layoutBox{}, fmt.Errorf("layout: negative text width")
		}
		if e.Width > 0 {
			m.Width = e.Width
		}
		box.size = image.Pt(m.Width, m.Height)
		box.draw = placeElement(&e, &e.ElementBase, m.Top)
		return box, nil
	case RectangleElement:
		box.size = image.Pt(e.Width, e.Height)
		box.draw = placeElement(&e, &e.ElementBase, 0)
	case ImageElement:
		box.draw = placeElement(&e, &e.ElementBase, 0)
	case AnimationElement:
		box.draw = placeElement(&e, &e.ElementBase, 0)
	case CountdownElement:
		box.draw = placeElement(&e, &e.ElementBase, 0)
	default:
		return layoutBox{}, fmt.Errorf("layout: expected an element value, got %T", l.Element)
	}
	if box.size.X <= 0 || box.size.Y <= 0 {
		return layoutBox{}, fmt.Errorf("layout: %s requires positive width and height", l.Element.elementType())
	}
	return box, nil
}

// The type switch gives each leaf its own copy. Only its anchor changes.
func placeElement[T Element](e *T, base *ElementBase, top int) func(image.Point) Element {
	return func(p image.Point) Element {
		base.X, base.Y, base.Align = p.X, p.Y-top, AlignTopLeft
		return *e
	}
}
