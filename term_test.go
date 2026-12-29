package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/stretchr/testify/assert"
)

func TestNewTerminal(t *testing.T) {
	term := New()
	assert.NotNil(t, term)

	term.Refresh() // ensure visuals set up
	assert.NotNil(t, term.content)
}

func TestTerminal_CreateRenderer_KeepsContent(t *testing.T) {
	term := New()
	term.Resize(fyne.NewSize(200, 100))
	term.handleOutput([]byte("Hello"))
	assert.Equal(t, "Hello", term.Text())

	grid, cursor := term.content, term.cursor
	// Fyne destroys renderers of widgets that have not been drawn for a while
	// (e.g. a background tab) and then calls CreateRenderer again.
	term.CreateRenderer()

	assert.Same(t, grid, term.content)
	assert.Same(t, cursor, term.cursor)
	assert.Equal(t, "Hello", term.Text())
}

func TestExitCode(t *testing.T) {
	term := New()
	assert.Equal(t, term.ExitCode(), int(-1))
}

func testExitCodeN(t *testing.T, n int) {
	term := New()
	term.Resize(fyne.NewSize(45, 45))
	go func() {
		_ = term.RunLocalShell()
	}()
	err := errors.New("NotYet")
	for err != nil {
		time.Sleep(50 * time.Millisecond)
		_, err = fmt.Fprintf(term, "exit %d\n", n)
	}
	for term.ExitCode() == -1 {
		time.Sleep(50 * time.Millisecond)
	}

	assert.Equal(t, n, term.ExitCode())
}

func TestExitCode01(t *testing.T) {
	testExitCodeN(t, 0)
	testExitCodeN(t, 1)
}

func TestTerminal_Resize(t *testing.T) {
	term := New()
	term.Resize(fyne.NewSize(45, 45))

	assert.Equal(t, uint(5), term.config.Columns)
	assert.Equal(t, uint(2), term.config.Rows)
}

func TestTerminal_Resize_Narrower(t *testing.T) {
	term := New()
	term.Resize(fyne.NewSize(85, 45))
	assert.Equal(t, uint(10), term.config.Columns)

	term.handleOutput([]byte("12345678"))
	assert.Equal(t, 8, term.cursorCol)

	term.Resize(fyne.NewSize(45, 45))
	assert.Equal(t, uint(5), term.config.Columns)
	assert.Equal(t, 4, term.cursorCol)

	term.handleOutput([]byte("abcdefgh"))
	assert.LessOrEqual(t, term.cursorCol, 5)
	for i, row := range term.content.Rows {
		if i == 0 {
			continue // written before we got narrower
		}
		assert.LessOrEqual(t, len(row.Cells), 5)
	}
}

func TestTerminal_Resize_KeepsCursorLine(t *testing.T) {
	for name, rows := range map[string]float32{"taller": 8, "shorter": 3} {
		t.Run(name, func(t *testing.T) {
			term := New()
			cell := term.guessCellSize()
			term.Resize(fyne.NewSize(10*cell.Width, 5*cell.Height))
			term.handleOutput([]byte(numberedLines(10)))

			term.Resize(fyne.NewSize(10*cell.Width, rows*cell.Height))
			term.handleOutput([]byte("X"))
			lines := strings.Split(term.Text(), "\n")
			assert.Equal(t, "L10X", lines[len(lines)-1])
		})
	}
}

func TestTerminal_Resize_AltBuffer(t *testing.T) {
	for name, rows := range map[string]float32{"taller": 8, "shorter": 3} {
		t.Run(name, func(t *testing.T) {
			term := New()
			cell := term.guessCellSize()
			term.Resize(fyne.NewSize(10*cell.Width, 5*cell.Height))
			term.handleOutput([]byte(numberedLines(10) + "\x1b[?1049h"))

			term.Resize(fyne.NewSize(10*cell.Width, rows*cell.Height))
			term.handleOutput([]byte("\x1b[?1049lX"))
			lines := strings.Split(term.Text(), "\n")
			assert.Equal(t, "L10X", lines[len(lines)-1])
		})
	}
}

func TestTerminal_RunWithConnection_WaitsForRefresh(t *testing.T) {
	term := New()
	term.Resize(fyne.NewSize(100, 100))

	app := fyne.CurrentApp()
	driver := &queueDriver{Driver: app.Driver()}
	fyne.SetCurrentApp(&queueApp{App: app, driver: driver})
	defer fyne.SetCurrentApp(app)

	_ = term.RunWithConnection(NopCloser(io.Discard), strings.NewReader("hello"))
	assert.Empty(t, driver.queue)
}

type queueDriver struct {
	fyne.Driver
	queue []func()
}

func (d *queueDriver) DoFromGoroutine(f func(), wait bool) {
	d.queue = append(d.queue, f)
	for wait && len(d.queue) > 0 {
		next := d.queue[0]
		d.queue = d.queue[1:]
		next()
	}
}

type queueApp struct {
	fyne.App
	driver fyne.Driver
}

func (a *queueApp) Driver() fyne.Driver {
	return a.driver
}

func TestTerminal_AddListener(t *testing.T) {
	term := New()
	listen := make(chan Config, 1)
	term.AddListener(listen)
	assert.Equal(t, 1, len(term.listeners))

	go term.onConfigure()
	select {
	case <-listen: // passed
	case <-time.After(time.Millisecond * 100):
		t.Error("Failed waiting for configure callback")
	}
	term.RemoveListener(listen)
	assert.Equal(t, 0, len(term.listeners))
}

func TestTerminal_SanitizePosition(t *testing.T) {
	tests := []struct {
		name   string
		pos    fyne.Position
		width  int
		height int
		want   fyne.Position
	}{
		{
			name:   "WithinBounds",
			pos:    fyne.NewPos(2, 3),
			width:  45,
			height: 45,
			want:   fyne.NewPos(2, 3),
		},
		{
			name:   "NegativeX",
			pos:    fyne.NewPos(-1, 2),
			width:  45,
			height: 45,
			want:   fyne.NewPos(0, 2),
		},
		{
			name:   "ExceedsWidth",
			pos:    fyne.NewPos(46, 2),
			width:  45,
			height: 45,
			want:   fyne.NewPos(45, 2),
		},
		{
			name:   "NegativeY",
			pos:    fyne.NewPos(3, -1),
			width:  45,
			height: 45,
			want:   fyne.NewPos(3, 0),
		},
		{
			name:   "ExceedsHeight",
			pos:    fyne.NewPos(3, 46),
			width:  45,
			height: 45,
			want:   fyne.NewPos(3, 45),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			term := New()
			term.Resize(fyne.NewSize(float32(tt.width), float32(tt.height)))

			got := term.sanitizePosition(tt.pos)

			if *got != tt.want {
				t.Errorf("got %v, want %v", *got, tt.want)
			}
		})
	}
}

func TestTerminal_WheelReachesApplication(t *testing.T) {
	term := New()
	buf := &bytes.Buffer{}
	term.in = NopCloser(buf)
	w := test.NewTempWindow(t, term)
	w.Resize(fyne.NewSize(200, 60))
	term.Resize(fyne.NewSize(200, 60))
	for i := 0; i < 20; i++ {
		term.handleOutput([]byte("line\r\n"))
	}
	row := term.guessCellSize().Height

	// with nobody tracking the mouse the wheel moves through the scrollback
	term.content.ScrollToBottom()
	bottom := term.content.ScrollOffset().Y
	assert.Greater(t, bottom, float32(0))
	test.Scroll(w.Canvas(), fyne.NewPos(10, 10), 0, row)
	assert.Equal(t, bottom-row, term.content.ScrollOffset().Y)
	assert.Empty(t, buf.String())

	// an application tracking the mouse gets the wheel instead
	term.handleOutput([]byte("\x1b[?1000h\x1b[?1006h"))
	test.Scroll(w.Canvas(), fyne.NewPos(10, 10), 0, -row)
	assert.Equal(t, "\x1b[<65;1;1M", buf.String())
	assert.Equal(t, bottom-row, term.content.ScrollOffset().Y)
}
