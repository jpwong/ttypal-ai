package launchui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// formScrollBar draws a vertical scrollbar next to a tview.Form. tview's Form
// already scrolls internally as focus moves; this primitive makes the position
// visible and gives the page a conventional scroll affordance.
type formScrollBar struct {
	*tview.Box
	form     *tview.Form
	dragging bool
	grab     int
}

func newFormScrollBar(form *tview.Form) *formScrollBar {
	return &formScrollBar{Box: tview.NewBox(), form: form}
}

// scrollMetrics returns the thumb height and position for the current content.
func scrollMetrics(total, visible int) (height, top int, ok bool) {
	if total <= visible || visible <= 0 {
		return 0, 0, false
	}
	height = visible * visible / total
	if height < 1 {
		height = 1
	}
	if height > visible {
		height = visible
	}
	return height, 0, true
}

func (s *formScrollBar) Draw(screen tcell.Screen) {
	s.Box.DrawForSubclass(screen, s)
	if s.form == nil {
		return
	}
	x, _, w, _ := s.GetInnerRect()
	if w <= 0 {
		return
	}
	_, formY, _, formH := s.form.GetInnerRect()
	if formH <= 0 {
		return
	}
	total, offset := formScrollState(s.form, formH)
	if total <= formH {
		return
	}

	track := tcell.StyleDefault.Foreground(tcell.ColorGray)
	thumb := tcell.StyleDefault.Foreground(tcell.ColorWhite)
	for i := 0; i < formH; i++ {
		screen.SetContent(x, formY+i, '│', nil, track)
	}
	height, _, _ := scrollMetrics(total, formH)
	maxOffset := total - formH
	maxTop := formH - height
	top := 0
	if maxOffset > 0 {
		top = offset * maxTop / maxOffset
	}
	for i := 0; i < height; i++ {
		screen.SetContent(x, formY+top+i, '█', nil, thumb)
	}
}

func (s *formScrollBar) MouseHandler() func(tview.MouseAction, *tcell.EventMouse, func(tview.Primitive)) (bool, tview.Primitive) {
	return s.WrapMouseHandler(func(action tview.MouseAction, event *tcell.EventMouse, setFocus func(tview.Primitive)) (bool, tview.Primitive) {
		if s.form == nil || event == nil {
			return false, nil
		}
		_, formY, _, formH := s.form.GetInnerRect()
		if formH <= 0 {
			return false, nil
		}
		mx, my := event.Position()
		total, offset := formScrollState(s.form, formH)
		height, _, ok := scrollMetrics(total, formH)
		if !ok {
			return false, nil
		}

		// Dragging continues even when the pointer leaves the one-column bar.
		if action == tview.MouseLeftUp {
			if s.dragging {
				s.dragging = false
				return true, nil
			}
			return false, nil
		}
		if action == tview.MouseMove && s.dragging {
			s.scrollTo(my, formY, formH, height, total, setFocus)
			return true, s
		}

		x, _, w, _ := s.GetInnerRect()
		if w <= 0 || mx < x || mx >= x+w || my < formY || my >= formY+formH {
			return false, nil
		}

		switch action {
		case tview.MouseLeftDown:
			maxOffset := total - formH
			maxTop := formH - height
			thumbTop := 0
			if maxOffset > 0 {
				thumbTop = offset * maxTop / maxOffset
			}
			if my >= formY+thumbTop && my < formY+thumbTop+height {
				s.grab = my - (formY + thumbTop)
			} else {
				s.grab = height / 2
			}
			s.dragging = true
			s.scrollTo(my, formY, formH, height, total, setFocus)
			return true, s
		case tview.MouseScrollUp:
			s.moveFocus(-1, setFocus)
			return true, nil
		case tview.MouseScrollDown:
			s.moveFocus(1, setFocus)
			return true, nil
		}
		return false, nil
	})
}

func (s *formScrollBar) scrollTo(my, formY, formH, thumbH, total int, setFocus func(tview.Primitive)) {
	maxTop := formH - thumbH
	if maxTop <= 0 {
		return
	}
	top := my - formY - s.grab
	if top < 0 {
		top = 0
	}
	if top > maxTop {
		top = maxTop
	}
	maxOffset := total - formH
	offset := top * maxOffset / maxTop
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	// tview scrolls to keep the focused element at the bottom edge, so map the
	// requested scroll offset to the bottom row of the visible window.
	targetRow := offset + formH - 1
	if targetRow >= total {
		targetRow = total - 1
	}
	index := formIndexAtOffset(s.form, targetRow)
	if index >= 0 {
		if setFocus != nil {
			setFocus(s.form)
		}
		s.form.SetFocus(index)
	}
}

func (s *formScrollBar) moveFocus(delta int, setFocus func(tview.Primitive)) {
	item, button := s.form.GetFocusedItemIndex()
	current := item
	if button >= 0 {
		current = s.form.GetFormItemCount() + button
	}
	total := s.form.GetFormItemCount() + s.form.GetButtonCount()
	next := current + delta
	if next < 0 {
		next = 0
	}
	if next >= total {
		next = total - 1
	}
	if next < 0 || next == current {
		return
	}
	if setFocus != nil {
		setFocus(s.form)
	}
	s.form.SetFocus(next)
}

// formIndexAtOffset returns the item or button index at a content row.
func formIndexAtOffset(form *tview.Form, offset int) int {
	row := 0
	for i := 0; i < form.GetFormItemCount(); i++ {
		h := form.GetFormItem(i).GetFieldHeight()
		if h <= 0 {
			h = 1
		}
		if offset < row+h {
			return i
		}
		row += h
	}
	if form.GetButtonCount() > 0 {
		row++ // blank line before buttons
		if offset <= row {
			return form.GetFormItemCount()
		}
		return form.GetFormItemCount() + form.GetButtonCount() - 1
	}
	return -1
}

// formScrollState mirrors the offset calculation in tview.Form.Draw for a
// vertical form with itemPadding 0. It returns the content height and the
// offset needed to keep the focused element visible.
func formScrollState(form *tview.Form, visible int) (total, offset int) {
	if form == nil || visible <= 0 {
		return 0, 0
	}
	itemIndex, buttonIndex := form.GetFocusedItemIndex()
	focusedTop, focusedHeight := -1, 1

	for i := 0; i < form.GetFormItemCount(); i++ {
		h := form.GetFormItem(i).GetFieldHeight()
		if h <= 0 {
			h = 1
		}
		if i == itemIndex {
			focusedTop, focusedHeight = total, h
		}
		total += h
	}
	if form.GetButtonCount() > 0 {
		total++ // blank line before the button row
		if buttonIndex >= 0 {
			focusedTop, focusedHeight = total, 1
		}
		total++ // button row
	}
	if focusedTop < 0 {
		return total, 0
	}
	bottom := focusedTop + focusedHeight
	if bottom > visible {
		offset = bottom - visible
		if focusedTop-offset < 0 {
			offset = focusedTop
		}
	}
	if maxOff := total - visible; offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}
	return total, offset
}
