package terminal

import (
	"image/color"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	widget2 "github.com/fyne-io/terminal/internal/widget"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/mobile"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	bufLen             = 32768 // 32KB buffer for output, to align with modern L1 cache
	highlightBitMask   = 0x55
	maxRefreshInterval = 17 * time.Millisecond
)

// Config is the state of a terminal, updated upon certain actions or commands.
// Use Terminal.OnConfigure hook to register for changes.
type Config struct {
	Title         string
	Rows, Columns uint
	PWD           string
}

type charSet int

const (
	charSetANSII charSet = iota
	charSetDECSpecialGraphics
	charSetAlternate
)

// Terminal is a terminal widget that loads a shell and handles input/output.
type Terminal struct {
	widget.BaseWidget
	fyne.ShortcutHandler
	content      *widget2.TermGrid
	config       Config
	listenerLock sync.Mutex
	listeners    []chan Config
	startDir     string
	command      []string // run in place of the shell, if set

	pty io.Closer
	in  io.WriteCloser
	out io.Reader

	bell, debug, focused                   bool
	bold, italic, underline, strikethrough bool
	currentFG, currentBG                   color.Color
	cursorRow, cursorCol                   int
	savedRow, savedCol                     int
	scrollTop, scrollBottom                int

	cursor                   *canvas.Rectangle
	cursorHidden, bufferMode bool // buffer mode is an xterm extension that impacts control keys
	cursorMoved              func()

	// Alternate screen buffer (used by curses/fullscreen apps via ?1049h/?47h)
	altSavedGrid    []widget.TextGridRow // saved main screen rows
	altSavedRow     int                  // saved cursor row, including scrollback
	altSavedCol     int                  // saved cursor col
	altBufferActive bool                 // true when alternate buffer is in use

	scrollbackMax int

	onMouseDown, onMouseUp func(int, fyne.KeyModifier, fyne.Position)
	sgrMouse               bool    // report the mouse in the SGR form (?1006)
	wheelRemainder         float32 // wheel travel not yet reported, less than a row
	g0Charset              charSet
	g1Charset              charSet
	useG1CharSet           bool

	selStart, selEnd *position
	selectClipSource *selectClipboard
	blockMode        bool
	selecting        bool
	mouseCursor      desktop.Cursor

	keyboardState struct {
		shiftPressed bool
		ctrlPressed  bool
		altPressed   bool
	}
	newLineMode            bool // new line mode or line feed mode
	bracketedPasteMode     bool
	disableAutoWrap        bool // disable auto wrap mode (DECAWM off)
	lastChar               rune // last graphic character output (for CSI b REP)
	state                  *parseState
	lastRefresh            time.Time
	blinking               bool
	printData              []byte
	printer                Printer
	cmd                    *exec.Cmd
	dirWatchDone           chan struct{} // closed to stop checking the working directory of cmd
	closeLock              sync.Mutex
	connected, stopping    bool
	readWriterConfigurator ReadWriterConfigurator
}

// Printer is used for spooling print data when its received.
type Printer interface {
	Print([]byte)
}

// PrinterFunc is a helper function to enable easy implementation of printers.
type PrinterFunc func([]byte)

// Print calls the PrinterFunc.
func (p PrinterFunc) Print(d []byte) {
	p(d)
}

// Cursor is used for displaying a specific cursor.
func (t *Terminal) Cursor() desktop.Cursor {
	if t == nil || t.mouseCursor == nil {
		return desktop.DefaultCursor
	}
	return t.mouseCursor
}

// AcceptsTab indicates that this widget will use the Tab key (avoids loss of focus).
func (t *Terminal) AcceptsTab() bool {
	return true
}

// AddListener registers a new outgoing channel that will have our Config sent each time it changes.
func (t *Terminal) AddListener(listener chan Config) {
	t.listenerLock.Lock()
	defer t.listenerLock.Unlock()

	t.listeners = append(t.listeners, listener)
}

// MinSize provides a size large enough that a terminal could technically funcion.
func (t *Terminal) MinSize() fyne.Size {
	s := t.guessCellSize()
	return fyne.NewSize(s.Width*2.5, s.Height*1.2) // just enough to get a terminal init
}

// MouseDown handles the down action for desktop mouse events.
func (t *Terminal) MouseDown(ev *desktop.MouseEvent) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(t); c != nil {
		c.Focus(t)
	}

	if t.hasSelectedText() {
		t.clearSelectedText()
	}
	if ev.Button == desktop.MouseButtonSecondary {
		t.pasteText(t.selectClipboard())
	}

	if t.onMouseDown == nil {
		return
	}

	switch ev.Button {
	case desktop.MouseButtonPrimary:
		t.onMouseDown(1, ev.Modifier, ev.Position)
	case desktop.MouseButtonSecondary:
		t.onMouseDown(2, ev.Modifier, ev.Position)
	}
}

// MouseUp handles the up action for desktop mouse events.
func (t *Terminal) MouseUp(ev *desktop.MouseEvent) {
	if t.onMouseDown == nil {
		return
	}

	switch ev.Button {
	case desktop.MouseButtonPrimary:
		t.onMouseUp(1, ev.Modifier, ev.Position)
	case desktop.MouseButtonSecondary:
		t.onMouseUp(2, ev.Modifier, ev.Position)
	}
}

// DoubleTapped handles the double tapped event.
func (t *Terminal) DoubleTapped(pe *fyne.PointEvent) {
	pos := t.sanitizePosition(pe.Position)
	termPos := t.getTermPosition(*pos)
	row, col := termPos.Row, termPos.Col

	if t.hasSelectedText() {
		t.clearSelectedText()
	}

	if row < 1 || row > len(t.content.Rows) {
		return
	}

	rowContent := t.content.Rows[row-1].Cells

	if col < 0 || col >= len(rowContent) {
		return // No valid character under the cursor, do nothing
	}

	start, end := col-1, col-1

	if !unicode.IsLetter(rowContent[start].Rune) && !unicode.IsDigit(rowContent[start].Rune) {
		return
	}

	for start > 0 && (unicode.IsLetter(rowContent[start-1].Rune) || unicode.IsDigit(rowContent[start-1].Rune)) {
		start--
	}
	if start < len(rowContent) && !unicode.IsLetter(rowContent[start].Rune) && !unicode.IsDigit(rowContent[start].Rune) {
		start++
	}
	for end < len(rowContent) && (unicode.IsLetter(rowContent[end].Rune) || unicode.IsDigit(rowContent[end].Rune)) {
		end++
	}
	if start == end {
		return
	}

	t.selStart = &position{Row: row, Col: start + 1}
	t.selEnd = &position{Row: row, Col: end}

	t.highlightSelectedText()
	t.selectClipboard().SetContent(t.SelectedText())
}

// RemoveListener de-registers a Config channel and closes it
func (t *Terminal) RemoveListener(listener chan Config) {
	t.listenerLock.Lock()
	defer t.listenerLock.Unlock()

	for i, l := range t.listeners {
		if l == listener {
			if i < len(t.listeners)-1 {
				t.listeners = append(t.listeners[:i], t.listeners[i+1:]...)
			} else {
				t.listeners = t.listeners[:i]
			}
			close(l)
			return
		}
	}
}

// Resize is called when this terminal widget has been resized.
// It ensures that the virtual terminal is within the bounds of the widget.
func (t *Terminal) Resize(s fyne.Size) {
	cellSize := t.guessCellSize()
	cols := uint(math.Floor(float64(s.Width) / float64(cellSize.Width)))
	rows := uint(math.Floor(float64(s.Height) / float64(cellSize.Height)))
	if (t.config.Columns == cols) && (t.config.Rows == rows) {
		return
	}

	t.BaseWidget.Resize(s)

	oldRows := int(t.config.Rows)
	cursorLine := t.rowOffset() + t.cursorRow
	t.config.Columns, t.config.Rows = cols, rows
	t.cursorRow = max(min(cursorLine-t.rowOffset(), int(rows)-1), 0)
	if t.scrollBottom == 0 || t.scrollBottom == oldRows-1 {
		t.scrollBottom = int(t.config.Rows) - 1
	}
	if cols > 0 && t.cursorCol > int(cols) {
		// we got narrower, keep the cursor on screen so that output will wrap
		t.moveCursor(t.cursorRow, int(cols)-1)
	}
	t.onConfigure()

	t.updatePTYSize()
}

// SetDebug turns on output about terminal codes and other errors if the parameter is `true`.
func (t *Terminal) SetDebug(debug bool) {
	t.debug = debug
}

// SetStartDir can be called before one of the Run calls to specify the initial directory.
func (t *Terminal) SetStartDir(path string) {
	t.startDir = path
}

// Tapped makes sure we ask for focus if user taps us.
func (t *Terminal) Tapped(ev *fyne.PointEvent) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(t); c != nil {
		c.Focus(t)
	}
}

// Text returns the visible contents of the terminal as a single string joined with `\n` (no style information).
func (t *Terminal) Text() string {
	off := t.rowOffset()
	end := off + int(t.config.Rows)
	if end > len(t.content.Rows) {
		end = len(t.content.Rows)
	}
	var b strings.Builder
	for i := off; i < end; i++ {
		if i > off {
			b.WriteByte('\n')
		}
		for _, c := range t.content.Rows[i].Cells {
			b.WriteRune(c.Rune)
		}
	}
	return b.String()
}

// ExitCode returns the exit code from the terminal's shell.
// Returns -1 if called before shell was started or before shell exited.
// Also returns -1 if shell was terminated by a signal.
func (t *Terminal) ExitCode() int {
	if t.cmd == nil {
		return -1
	}
	return t.cmd.ProcessState.ExitCode()
}

// TouchCancel handles the tap action for mobile apps that lose focus during tap.
func (t *Terminal) TouchCancel(ev *mobile.TouchEvent) {
	if t.onMouseUp != nil {
		t.onMouseUp(1, 0, ev.Position)
	}
}

// TouchDown handles the down action for mobile touch events.
func (t *Terminal) TouchDown(ev *mobile.TouchEvent) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(t); c != nil {
		c.Focus(t)
	}

	if t.onMouseDown != nil {
		t.onMouseDown(1, 0, ev.Position)
	}
}

// TouchUp handles the up action for mobile touch events.
func (t *Terminal) TouchUp(ev *mobile.TouchEvent) {
	if t.onMouseUp != nil {
		t.onMouseUp(1, 0, ev.Position)
	}
}

func (t *Terminal) onConfigure() {
	t.listenerLock.Lock()
	for _, l := range t.listeners {
		select {
		case l <- t.config:
		default:
			// channel blocked, might be closed
		}
	}
	t.listenerLock.Unlock()
}

func (t *Terminal) open() error {
	for t.config.Columns <= 2 { // wait until it has a valid area
		if t.isStopping() {
			return nil
		}
		time.Sleep(time.Millisecond * 10)
	}
	in, out, pty, err := t.startPTY()
	if err != nil {
		return err
	}

	t.in, t.out = in, out
	if t.readWriterConfigurator != nil {
		t.out, t.in = t.readWriterConfigurator.SetupReadWriter(out, in)
	}

	t.pty = pty
	t.setConnected()

	t.updatePTYSize()
	return nil
}

// Close stops this terminal, hanging up the connection so that anything running in it will exit.
// Unlike Exit this does not rely on the running program responding to input.
// A terminal cannot be run again after it has been closed.
func (t *Terminal) Close() {
	t.closeLock.Lock()
	t.stopping = true
	connected := t.connected
	t.closeLock.Unlock()

	if connected {
		t.hangup()
	}
	_ = t.close()
}

// Exit requests that this terminal exits.
// If there are embedded shells it will exit the child one only.
func (t *Terminal) Exit() {
	_, _ = t.Write([]byte{0x4})
}

func (t *Terminal) close() error {
	t.closeLock.Lock()
	defer t.closeLock.Unlock()
	if !t.connected {
		return nil // never opened, or Close got here first
	}
	t.connected = false

	if t.dirWatchDone != nil {
		close(t.dirWatchDone)
		t.dirWatchDone = nil
	}
	if t.in != t.pty {
		_ = t.in.Close() // we may already be closed
	}
	if t.pty == nil {
		return nil
	}

	return t.pty.Close()
}

func (t *Terminal) isStopping() bool {
	t.closeLock.Lock()
	defer t.closeLock.Unlock()

	return t.stopping
}

func (t *Terminal) setConnected() {
	t.closeLock.Lock()
	defer t.closeLock.Unlock()

	t.connected = true
}

// don't call often - should we cache?
func (t *Terminal) guessCellSize() fyne.Size {
	cell := canvas.NewText("M", color.White)
	cell.TextStyle.Monospace = true

	scale := t.Theme().Size(theme.SizeNameText) / theme.TextSize()
	min := cell.MinSize()
	return fyne.NewSize(float32(math.Round(float64(min.Width*scale))), float32(math.Round(float64(min.Height*scale))))
}

func (t *Terminal) run() {
	buf := make([]byte, bufLen)
	var leftOver []byte
	for {
		num, err := t.out.Read(buf)
		if err != nil {
			if t.cmd != nil {
				// wait for cmd (shell) to exit, populates ProcessState.ExitCode
				_ = t.cmd.Wait()
			}
			if err == io.EOF || err.Error() == "EOF" {
				break // term exit on macOS
			} else if err, ok := err.(*os.PathError); ok &&
				(err.Err.Error() == "input/output error" || err.Err.Error() == "file already closed") {
				break // broken pipe, terminal exit
			}

			fyne.LogError("pty read error", err)
		}

		lenLeftOver := len(leftOver)
		fullBuf := buf
		if lenLeftOver > 0 {
			fullBuf = append(leftOver, buf[:num]...)
			num += lenLeftOver
		}

		if t.content == nil {
			return
		}

		leftOver = t.handleOutput(fullBuf[:num])
		if len(leftOver) == 0 || time.Since(t.lastRefresh) > maxRefreshInterval {
			t.lastRefresh = time.Now()
			fyne.DoAndWait(func() {
				t.content.ScrollToBottom()
				t.Refresh()
			})
		}
	}
}

// RunLocalShell starts the terminal by loading a shell and starting to process the input/output.
func (t *Terminal) RunLocalShell() error {
	t.config.PWD = t.startingDir()
	for t.config.Columns == 0 { // don't load the TTY until our output is configured
		if t.isStopping() {
			return nil
		}
		time.Sleep(time.Millisecond * 50)
	}
	err := t.open()
	if err != nil {
		return err
	}
	if t.isStopping() { // closed whilst we were opening
		return t.close()
	}

	t.run()

	return t.close()
}

// RunLocalCommand starts the terminal by running the named program, instead of a shell, and
// starting to process the input/output. The arguments are passed to the program as they are,
// no shell is involved. It returns once the program has exited.
func (t *Terminal) RunLocalCommand(name string, args ...string) error {
	t.command = append([]string{name}, args...)
	return t.RunLocalShell()
}

// RunWithConnection starts the terminal by connecting to an external resource like an SSH connection.
func (t *Terminal) RunWithConnection(in io.WriteCloser, out io.Reader) error {
	pwd := t.startDir
	if pwd == "" {
		pwd, _ = os.Getwd()
	}
	fyne.DoAndWait(func() {
		t.config.PWD = pwd
	})
	for t.columns() == 0 { // don't load the TTY until our output is configured
		if t.isStopping() {
			return nil
		}
		time.Sleep(time.Millisecond * 50)
	}
	t.out = out
	if t.readWriterConfigurator != nil {
		t.out, in = t.readWriterConfigurator.SetupReadWriter(out, in)
	}
	fyne.DoAndWait(func() {
		t.in = in
	})
	t.setConnected()
	if t.isStopping() { // closed whilst we were connecting
		return t.close()
	}

	t.run()

	return t.close()
}

func (t *Terminal) columns() (cols uint) {
	fyne.DoAndWait(func() {
		cols = t.config.Columns
	})
	return cols
}

// Write is used to send commands into an open terminal connection.
// Errors will be returned if the connection is not established, has closed, or there was a problem in transmission.
func (t *Terminal) Write(b []byte) (int, error) {
	if t.in == nil {
		return 0, io.EOF
	}

	return t.in.Write(b)
}

func (t *Terminal) setupShortcuts() {
	var paste fyne.Shortcut
	paste = &desktop.CustomShortcut{KeyName: fyne.KeyV, Modifier: fyne.KeyModifierShift | fyne.KeyModifierShortcutDefault}
	if runtime.GOOS == "darwin" {
		paste = &fyne.ShortcutPaste{} // we look up clipboard later
	}
	t.AddShortcut(paste,
		func(sh fyne.Shortcut) {
			clip := fyne.CurrentApp().Clipboard()
			if ps, ok := sh.(*fyne.ShortcutPaste); ok && ps.Secondary {
				clip = t.selectClipboard()
			}
			t.pasteText(clip)
		})
	var shortcutCopy fyne.Shortcut
	shortcutCopy = &desktop.CustomShortcut{KeyName: fyne.KeyC, Modifier: fyne.KeyModifierShift | fyne.KeyModifierShortcutDefault}
	if runtime.GOOS == "darwin" {
		shortcutCopy = &fyne.ShortcutCopy{} // we look up clipboard later
	}

	t.AddShortcut(shortcutCopy,
		func(_ fyne.Shortcut) {
			t.copySelectedText(fyne.CurrentApp().Clipboard())
		})
}

func (t *Terminal) startingDir() string {
	if t.startDir == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			return home
		}
	}

	return t.startDir
}

// New sets up a new terminal instance with the bash shell
func New() *Terminal {
	t := &Terminal{
		mouseCursor:   desktop.DefaultCursor,
		in:            discardWriter{},
		scrollbackMax: 1000,
	}
	t.ExtendBaseWidget(t)

	return t
}

// rowOffset returns the number of scrollback rows above the visible terminal area.
func (t *Terminal) rowOffset() int {
	if t.content == nil {
		return 0
	}
	off := len(t.content.Rows) - int(t.config.Rows)
	if off < 0 {
		return 0
	}
	return off
}

func (t *Terminal) fillScreen() {
	for len(t.content.Rows) < int(t.config.Rows) {
		t.content.Rows = append(t.content.Rows, widget.TextGridRow{})
	}
}

// trimScrollback removes excess scrollback rows beyond the configured maximum.
func (t *Terminal) trimScrollback() {
	excess := len(t.content.Rows) - int(t.config.Rows) - t.scrollbackMax
	if excess > 0 {
		t.content.Rows = t.content.Rows[excess:]
	}
}

// sanitizePosition ensures that the given position p is within the bounds of the terminal.
// If the position is outside the bounds, it adjusts the coordinates to the nearest valid values.
// The adjusted position is then returned.
func (t *Terminal) sanitizePosition(p fyne.Position) *fyne.Position {
	size := t.Size()
	width, height := size.Width, size.Height
	if p.X < 0 {
		p.X = 0
	} else if p.X > width {
		p.X = width
	}

	if p.Y < 0 {
		p.Y = 0
	} else if p.Y > height {
		p.Y = height
	}

	return &p
}

// Dragged is called by fyne when the left mouse is down and moved whilst over the widget.
func (t *Terminal) Dragged(d *fyne.DragEvent) {
	if t.selecting {
		// clear the highlight applied by the previous drag event
		sr, sc, er, ec := t.getSelectedRange()
		widget2.ClearHighlightRange(t.content, t.blockMode, sr, sc, er, ec)
	} else {
		// the first drag event arrives after the pointer has already moved, so
		// take away the delta to find the cell the drag actually started from
		start := t.getTermPosition(*t.sanitizePosition(d.Position.Subtract(d.Dragged)))
		t.selStart = &start
		t.blockMode = t.keyboardState.altPressed
		t.selecting = true
	}

	t.mouseCursor = desktop.TextCursor
	end := t.getTermPosition(*t.sanitizePosition(d.Position))
	t.selEnd = &end
	t.highlightSelectedText()
}

// DragEnd is called by fyne when the left mouse is released after a Drag event.
func (t *Terminal) DragEnd() {
	if t.selecting {
		t.selectClipboard().SetContent(t.SelectedText())
	}
	t.selecting = false
}

// SetReadWriter sets the readWriterConfigurator function that will be used when creating a new terminal.
// The readWriterConfigurator function is responsible for setting up the I/O readers and writers.
func (t *Terminal) SetReadWriter(mw ReadWriterConfigurator) {
	t.readWriterConfigurator = mw
}

// ReadWriterConfigurator is an interface that defines the methods required to set up
// the input (reader) and output (writer) streams for the terminal.
// Implementations of this interface can modify or wrap the reader and writer.
type ReadWriterConfigurator interface {
	// SetupReadWriter configures the input and output streams for the terminal.
	// It takes an input reader (r) and an output writer (w) as arguments.
	// The function returns a possibly modified reader and writer that
	// the terminal will use for I/O operations.
	SetupReadWriter(r io.Reader, w io.WriteCloser) (io.Reader, io.WriteCloser)
}

// ReadWriterConfiguratorFunc is a function type that matches the signature of the
// SetupReadWriter method in the Middleware interface.
type ReadWriterConfiguratorFunc func(r io.Reader, w io.WriteCloser) (io.Reader, io.WriteCloser)

// SetupReadWriter allows ReadWriterConfiguratorFunc to satisfy the Middleware interface.
// It calls the ReadWriterConfiguratorFunc itself.
func (m ReadWriterConfiguratorFunc) SetupReadWriter(r io.Reader, w io.WriteCloser) (io.Reader, io.WriteCloser) {
	return m(r, w)
}
