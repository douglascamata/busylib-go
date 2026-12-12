package busybar_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/douglascamata/busylib-go/busybar"
)

func ExampleLayout_Elements() {
	row := busybar.Layout{
		Kind: busybar.LayoutRow, Align: busybar.AlignCenter, Gap: 2,
		Children: []busybar.Layout{
			{Element: busybar.ImageElement{ElementBase: busybar.ElementBase{ID: "icon"}, Path: "done.png"}, Width: 8, Height: 8},
			{Element: busybar.TextElement{ElementBase: busybar.ElementBase{ID: "message"}, Text: "Ready", Font: busybar.FontSmall}},
		},
	}
	elements, err := row.Elements()
	if err != nil {
		panic(err)
	}
	draw := busybar.DisplayDrawParams{ApplicationName: "laundry", Elements: elements}
	icon := draw.Elements[0].(busybar.ImageElement)
	text := draw.Elements[1].(busybar.TextElement)
	fmt.Println(icon.X, icon.Y, text.X, text.Y)
	// Output: 20 4 30 3
}

func TestNestedLayout(t *testing.T) {
	text := busybar.TextElement{
		ElementBase: busybar.ElementBase{ID: "status", X: 9, Y: 7, Align: busybar.AlignCenter, Display: busybar.DisplayFront, Timeout: 5},
		Text:        "Wi", Font: busybar.FontSmall, Color: "#FFFFFFFF",
	}
	stack := busybar.Layout{
		Kind: busybar.LayoutStack, Align: busybar.AlignCenter,
		Children: []busybar.Layout{
			{Element: busybar.RectangleElement{Width: 72, Height: 16, Fill: busybar.FillSolid}},
			{Kind: busybar.LayoutRow, Gap: 2, Align: busybar.AlignMidLeft, Padding: busybar.Padding{Left: 2, Right: 4}, Children: []busybar.Layout{
				{Element: busybar.AnimationElement{Path: "done.anim", Loop: true}, Width: 8, Height: 8},
				{Kind: busybar.LayoutColumn, Align: busybar.AlignTopRight, Gap: 1, Padding: busybar.Padding{Top: 1, Bottom: 2}, Children: []busybar.Layout{
					{Element: text},
					{Element: busybar.CountdownElement{Timestamp: "123"}, Width: 12, Height: 5},
				}},
			}},
		},
	}
	got, err := stack.Elements()
	if err != nil {
		t.Fatal(err)
	}
	// The row is 28x14 at (22,1). The column starts at (34,1).
	wantText := text
	wantText.X, wantText.Y, wantText.Align = 38, 0, busybar.AlignTopLeft
	want := []busybar.Element{
		busybar.RectangleElement{ElementBase: busybar.ElementBase{Align: busybar.AlignTopLeft}, Width: 72, Height: 16, Fill: busybar.FillSolid},
		busybar.AnimationElement{ElementBase: busybar.ElementBase{X: 24, Y: 4, Align: busybar.AlignTopLeft}, Path: "done.anim", Loop: true},
		wantText,
		busybar.CountdownElement{ElementBase: busybar.ElementBase{X: 34, Y: 8, Align: busybar.AlignTopLeft}, Timestamp: "123"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if stack.Children[1].Children[1].Children[0].Element != text {
		t.Fatal("layout changed the input")
	}
}

func TestLayoutScrollWidthAndOverflow(t *testing.T) {
	for _, tc := range []struct{ width, x int }{{24, 9}, {10, 1}} {
		row := busybar.Layout{
			Kind: busybar.LayoutRow, Align: busybar.AlignBottomRight, Width: tc.width, Height: 10,
			Padding: busybar.Padding{Left: 1, Right: 2, Bottom: 1}, Gap: 1,
			Children: []busybar.Layout{
				{Element: busybar.TextElement{Text: "long text", Font: busybar.FontBold, Width: 10, ScrollRate: 1200}},
				{Element: busybar.RectangleElement{Width: 2, Height: 3}},
			},
		}
		got, err := row.Elements()
		if err != nil {
			t.Fatal(err)
		}
		text, rect := got[0].(busybar.TextElement), got[1].(busybar.RectangleElement)
		if text.X != tc.x || text.Y != 0 || text.Width != 10 || text.ScrollRate != 1200 || rect.X != tc.x+11 || rect.Y != 6 {
			t.Fatalf("width %d: %+v", tc.width, got)
		}
	}
}

func TestInvalidLayout(t *testing.T) {
	for _, l := range []busybar.Layout{
		{}, {Kind: "diagonal"}, {Kind: busybar.LayoutRow, Align: "unknown"},
		{Kind: busybar.LayoutStack, Gap: 1}, {Kind: busybar.LayoutColumn, Padding: busybar.Padding{Left: -1}},
		{Kind: busybar.LayoutRow, Element: busybar.ImageElement{}},
		{Element: busybar.TextElement{Font: "unknown"}}, {Element: busybar.ImageElement{}, Width: 8},
		{Kind: busybar.LayoutRow, Children: []busybar.Layout{{Element: busybar.RectangleElement{Width: 1, Height: 1}}, {Element: busybar.CountdownElement{}}}},
	} {
		if got, err := l.Elements(); err == nil || got != nil {
			t.Errorf("layout %+v returned %+v, %v", l, got, err)
		}
	}
}
