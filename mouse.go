package terminal

import (
	"fmt"

	"fyne.io/fyne/v2"
)

// Button codes that report the mouse wheel to an application, as in xterm.
const (
	mouseWheelUp   = 64
	mouseWheelDown = 65
)

// wheelLines is how many lines each row of wheel travel moves a full screen application that
// does not track the mouse, by sending it that many cursor keys.
const wheelLines = 3

func (t *Terminal) handleMouseDownV200(btn int, mods fyne.KeyModifier, pos fyne.Position) {
	_, _ = t.Write(t.encodeMouse(btn, false, mods, pos))
}

func (t *Terminal) handleMouseDownX10(btn int, _ fyne.KeyModifier, pos fyne.Position) {
	_, _ = t.Write(t.encodeMouse(btn, false, 0, pos))
}

func (t *Terminal) handleMouseUpV200(btn int, mods fyne.KeyModifier, pos fyne.Position) {
	_, _ = t.Write(t.encodeMouse(btn, true, mods, pos))
}

func (t *Terminal) handleMouseUpX10(_ int, _ fyne.KeyModifier, _ fyne.Position) {
	// no-op for X10 mode
}

// scrolled decides who gets a mouse wheel event.
// An application that tracks the mouse is sent wheel reports, and one running on the alternate
// screen without mouse tracking is sent cursor keys instead, as xterm does.
// Otherwise the wheel scrolls back through the terminal history.
func (t *Terminal) scrolled(ev *fyne.ScrollEvent) {
	if t.onMouseDown == nil && !t.altBufferActive {
		t.wheelRemainder = 0
		t.content.ScrollBy(ev)
		return
	}
	if t.in == nil {
		return
	}

	rows, up := t.wheelRows(ev.Scrolled.DY)
	for i := 0; i < rows; i++ {
		if t.onMouseDown != nil {
			button := mouseWheelDown
			if up {
				button = mouseWheelUp
			}
			_, _ = t.Write(t.encodeMouse(button, false, 0, ev.Position))
			continue
		}

		key := fyne.KeyDown
		if up {
			key = fyne.KeyUp
		}
		for j := 0; j < wheelLines; j++ {
			t.typeCursorKey(key)
		}
	}
}

// wheelRows converts wheel travel into whole rows so that a fast wheel and a smooth trackpad
// move the content at a similar rate. Any part of a row left over is carried to the next event,
// unless the wheel changes direction.
func (t *Terminal) wheelRows(dy float32) (rows int, up bool) {
	if (dy > 0) != (t.wheelRemainder > 0) {
		t.wheelRemainder = 0
	}
	t.wheelRemainder += dy

	step := t.guessCellSize().Height
	rows = int(t.wheelRemainder / step)
	t.wheelRemainder -= float32(rows) * step

	if rows < 0 {
		return -rows, false
	}
	return rows, true
}

// encodeMouse returns the sequence that reports a mouse button, or the wheel, at pos to the application.
// The X10 form is used unless the application asked for SGR encoding, which also works beyond 223 cells.
func (t *Terminal) encodeMouse(button int, release bool, mods fyne.KeyModifier, pos fyne.Position) []byte {
	p := t.getScreenPosition(pos)

	btn := button - 1
	if button >= mouseWheelUp {
		btn = button // the wheel codes are sent as they are
	}
	if release && !t.sgrMouse {
		btn = 3 // the X10 encoding cannot say which button was released
	}

	if mods&fyne.KeyModifierShift != 0 {
		btn += 4
	}
	if mods&fyne.KeyModifierAlt != 0 {
		btn += 8
	}
	if mods&fyne.KeyModifierControl != 0 {
		btn += 16
	}

	if t.sgrMouse {
		final := 'M'
		if release {
			final = 'm'
		}
		return []byte(fmt.Sprintf("%c[<%d;%d;%d%c", asciiEscape, btn, p.Col, p.Row, final))
	}

	return []byte{asciiEscape, '[', 'M', 32 + byte(btn), 32 + byte(p.Col), 32 + byte(p.Row)}
}
