package launchui

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestFormScrollStateCountsItemsAndButtons(t *testing.T) {
	form := tview.NewForm()
	form.AddInputField("a", "", 10, nil, nil)
	form.AddInputField("b", "", 10, nil, nil)
	form.AddButton("ok", func() {})
	form.SetRect(0, 0, 40, 5)

	total, offset := formScrollState(form, 3)
	if total != 4 {
		t.Fatalf("total = %d, want 4", total)
	}
	if offset != 0 {
		t.Fatalf("offset without focus = %d, want 0", offset)
	}
}

func TestScrollBarClickMovesFocus(t *testing.T) {
	form := tview.NewForm()
	for i := 0; i < 6; i++ {
		form.AddInputField("f", "", 10, nil, nil)
	}
	form.SetRect(0, 0, 40, 5)
	form.SetFocus(0)
	bar := newFormScrollBar(form)
	bar.SetRect(40, 0, 1, 5)

	handler := bar.MouseHandler()
	consumed, capture := handler(tview.MouseLeftDown, tcell.NewEventMouse(40, 3, tcell.Button1, tcell.ModNone), func(tview.Primitive) {})
	if !consumed || capture != bar {
		t.Fatalf("click consumed=%v capture=%v", consumed, capture)
	}
	item, _ := form.GetFocusedItemIndex()
	if item < 2 {
		t.Fatalf("focused item = %d, want a lower field", item)
	}
	_, formY, _, formH := form.GetInnerRect()
	total, offset := formScrollState(form, formH)
	if total <= formH || offset == 0 {
		t.Fatalf("scroll state total=%d visible=%d offset=%d formY=%d", total, formH, offset, formY)
	}
}

func TestScrollBarDragToBottomFocusesLastItem(t *testing.T) {
	form := tview.NewForm()
	for i := 0; i < 8; i++ {
		form.AddInputField("f", "", 10, nil, nil)
	}
	form.SetRect(0, 0, 40, 6)
	form.SetFocus(0)
	bar := newFormScrollBar(form)
	bar.SetRect(40, 0, 1, 6)

	handler := bar.MouseHandler()
	handler(tview.MouseLeftDown, tcell.NewEventMouse(40, 4, tcell.Button1, tcell.ModNone), func(tview.Primitive) {})
	item, _ := form.GetFocusedItemIndex()
	if item != 7 {
		t.Fatalf("focused item = %d, want 7", item)
	}
	_, formY, _, formH := form.GetInnerRect()
	total, offset := formScrollState(form, formH)
	if total != 8 || formH != 4 || offset != 4 {
		t.Fatalf("scroll state total=%d visible=%d offset=%d formY=%d", total, formH, offset, formY)
	}
}
