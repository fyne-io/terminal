package terminal

import (
	"bytes"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"github.com/stretchr/testify/assert"
)

func TestEncodeMouse(t *testing.T) {
	term := New()
	assert.Equal(t, "\x1b[M !!", string(term.encodeMouse(1, false, 0, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[M!$#", string(term.encodeMouse(2, false, 0, fyne.NewPos(30, 36))))
	assert.Equal(t, "\x1b[M#!!", string(term.encodeMouse(1, true, 0, fyne.NewPos(4, 4))))
}

func TestEncodeMouse_ScrollBack(t *testing.T) {
	term := New()
	w := test.NewTempWindow(t, term)
	w.SetPadded(false)
	cell := term.guessCellSize()
	w.Resize(fyne.NewSize(10*cell.Width, 5.5*cell.Height))
	term.handleOutput([]byte(numberedLines(10)))
	term.content.Refresh()
	term.content.ScrollToBottom()

	screenTop := float32(term.rowOffset())*cell.Height - term.content.ScrollOffset().Y
	assert.Equal(t, "\x1b[M !!", string(term.encodeMouse(1, false, 0, fyne.NewPos(1, screenTop+cell.Height*0.75))))

	term.content.ScrollToTop()
	assert.Equal(t, "\x1b[M !!", string(term.encodeMouse(1, false, 0, fyne.NewPos(1, 1))))
}

func TestEncodeMouse_Mods(t *testing.T) {
	term := New()
	assert.Equal(t, "\x1b[M$!!", string(term.encodeMouse(1, false,
		fyne.KeyModifierShift, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[M4!!", string(term.encodeMouse(1, false,
		fyne.KeyModifierShift|fyne.KeyModifierControl, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[M%!!", string(term.encodeMouse(2, false,
		fyne.KeyModifierShift, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[M5!!", string(term.encodeMouse(2, false,
		fyne.KeyModifierShift|fyne.KeyModifierControl, fyne.NewPos(4, 4))))
}

func TestEncodeMouse_SGR(t *testing.T) {
	term := New()
	term.handleOutput([]byte("\x1b[?1006h"))

	assert.Equal(t, "\x1b[<0;1;1M", string(term.encodeMouse(1, false, 0, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[<1;1;1m", string(term.encodeMouse(2, true, 0, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[<4;1;1M", string(term.encodeMouse(1, false, fyne.KeyModifierShift, fyne.NewPos(4, 4))))
	assert.Equal(t, "\x1b[<64;1;1M", string(term.encodeMouse(mouseWheelUp, false, 0, fyne.NewPos(4, 4))))

	term.handleOutput([]byte("\x1b[?1006l"))
	assert.Equal(t, "\x1b[M !!", string(term.encodeMouse(1, false, 0, fyne.NewPos(4, 4))))
}

func TestScrolled_ReportsWheel(t *testing.T) {
	term := New()
	buf := &bytes.Buffer{}
	term.in = NopCloser(buf)
	term.handleOutput([]byte("\x1b[?1000h\x1b[?1006h"))
	row := term.guessCellSize().Height

	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, row*2)})
	assert.Equal(t, "\x1b[<64;1;1M\x1b[<64;1;1M", buf.String())

	buf.Reset()
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -row)})
	assert.Equal(t, "\x1b[<65;1;1M", buf.String())

	// without SGR the wheel uses the X10 button codes
	buf.Reset()
	term.handleOutput([]byte("\x1b[?1006l"))
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -row)})
	assert.Equal(t, "\x1b[Ma!!", buf.String())
}

func TestScrolled_CarriesRemainder(t *testing.T) {
	term := New()
	buf := &bytes.Buffer{}
	term.in = NopCloser(buf)
	term.handleOutput([]byte("\x1b[?1000h\x1b[?1006h"))
	row := term.guessCellSize().Height

	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, row*0.6)})
	assert.Empty(t, buf.String())
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, row*0.6)})
	assert.Equal(t, "\x1b[<64;1;1M", buf.String())

	// changing direction forgets what was left over so the first step is not lost
	buf.Reset()
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -row)})
	assert.Equal(t, "\x1b[<65;1;1M", buf.String())
}

func TestScrolled_AltScreenSendsCursorKeys(t *testing.T) {
	term := New()
	term.Refresh() // ensure visuals set up
	buf := &bytes.Buffer{}
	term.in = NopCloser(buf)
	term.handleOutput([]byte("\x1b[?1049h"))
	row := term.guessCellSize().Height

	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, row)})
	assert.Equal(t, strings.Repeat("\x1bOA", wheelLines), buf.String())

	buf.Reset()
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -row)})
	assert.Equal(t, strings.Repeat("\x1bOB", wheelLines), buf.String())

	// back on the main screen the wheel is for the scrollback, not the application
	buf.Reset()
	term.handleOutput([]byte("\x1b[?1049l"))
	term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, row)})
	assert.Empty(t, buf.String())
}

func TestScrolled_NoConnection(t *testing.T) {
	term := New()
	term.handleOutput([]byte("\x1b[?1000h"))

	assert.NotPanics(t, func() {
		term.scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, 100)})
	})
}
