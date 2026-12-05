package terminal

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	widget2 "github.com/fyne-io/terminal/internal/widget"
)

const cursorWidth = 2

// wheelArea is an invisible layer over the grid that receives the mouse wheel events.
// The grid's own scroll container would otherwise take them all, but an application that
// tracks the mouse or runs full screen needs to get them instead of the scrollback.
type wheelArea struct {
	widget.BaseWidget
	term *Terminal
}

func newWheelArea(term *Terminal) *wheelArea {
	w := &wheelArea{term: term}
	w.ExtendBaseWidget(w)
	return w
}

// CreateRenderer is a private method to Fyne which links this widget to its renderer
func (w *wheelArea) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}

// Scrolled passes the wheel event to the terminal to decide who should get it.
func (w *wheelArea) Scrolled(ev *fyne.ScrollEvent) {
	w.term.scrolled(ev)
}

type render struct {
	term  *Terminal
	wheel *wheelArea
}

func (r *render) Layout(s fyne.Size) {
	r.term.content.Resize(s)
	r.wheel.Resize(s)
}

func (r *render) MinSize() fyne.Size {
	return fyne.NewSize(0, 0) // don't get propped open by the text cells
}

func (r *render) Refresh() {
	fyne.Do(func() { // TODO fix root cause in refresh on wrong thread
		r.moveCursor()
		r.term.refreshCursor()
	})

	r.term.content.Refresh()
}

func (r *render) BackgroundColor() color.Color {
	return color.Transparent
}

func (r *render) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.term.content, r.term.cursor, r.wheel}
}

func (r *render) Destroy() {
}

func (r *render) moveCursor() {
	cell := r.term.guessCellSize()
	contentRow := r.term.rowOffset() + r.term.cursorRow

	// The cursor sits over the grid, so take away any scroll offset to line it up with its cell.
	pos := fyne.NewPos(cell.Width*float32(r.term.cursorCol), cell.Height*float32(contentRow))
	r.term.cursor.Move(pos.Subtract(r.term.content.ScrollOffset()))
}

func (t *Terminal) refreshCursor() {
	// when scrolled back through history the cursor row is below the visible area
	height := t.Size().Height
	scrolledAway := height > 0 && t.cursor.Position().Y >= height

	t.cursor.Hidden = !t.focused || t.cursorHidden || scrolledAway
	if t.bell {
		t.cursor.FillColor = theme.Color(theme.ColorNameError)
	} else {
		t.cursor.FillColor = theme.Color(theme.ColorNamePrimary)
	}
	t.cursor.Resize(fyne.NewSize(cursorWidth, t.guessCellSize().Height))
	t.cursor.Refresh()
}

// CreateRenderer requests a new renderer for this terminal (just a wrapper around the TextGrid)
func (t *Terminal) CreateRenderer() fyne.WidgetRenderer {
	t.ExtendBaseWidget(t)

	// Retain any existing content when a new renderer is created.
	if t.content == nil {
		t.content = widget2.NewTermGrid()
		t.setupShortcuts()
	}

	if t.cursor == nil {
		t.cursor = canvas.NewRectangle(theme.Color(theme.ColorNamePrimary))
		t.cursor.Hidden = true
		t.cursor.Resize(fyne.NewSize(cursorWidth, t.guessCellSize().Height))
	}

	r := &render{term: t, wheel: newWheelArea(t)}
	t.cursorMoved = r.moveCursor
	t.content.OnScrolled = func(fyne.Position) {
		// keep the cursor over its cell as the rows move beneath it
		r.moveCursor()
		t.refreshCursor()
	}
	return r
}
