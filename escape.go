package terminal

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

var escapes = map[rune]func(*Terminal, string){
	'@': escapeInsertChars,
	'A': escapeMoveCursorUp,
	'B': escapeMoveCursorDown,
	'C': escapeMoveCursorRight,
	'D': escapeMoveCursorLeft,
	'd': escapeMoveCursorRow,
	'H': escapeMoveCursor,
	'f': escapeMoveCursor,
	'G': escapeMoveCursorCol,
	'h': escapePrivateModeOn,
	'L': escapeInsertLines,
	'l': escapePrivateModeOff,
	'm': escapeColorMode,
	'J': escapeEraseInScreen,
	'K': escapeEraseInLine,
	'P': escapeDeleteChars,
	'r': escapeSetScrollArea,
	's': escapeSaveCursor,
	'S': escapeScrollUp,
	'u': escapeRestoreCursor,
	'i': escapePrinterMode,
	'c': escapeDeviceAttribute,
	'X': escapeEraseChars,
	'M': escapeDeleteLines,
	'T': escapeScrollDown,
	'b': escapeRepeatChar,
	't': escapeWindowOps,
	'n': escapeDeviceStatusReport,
	'p': escapeRequestMode,
	'q': escapeQueryVersion,
}

func (t *Terminal) handleEscape(code string) {
	code = trimLeftZeros(code)
	if code == "" {
		return
	}

	final, size := utf8.DecodeLastRuneInString(code)
	if esc, ok := escapes[final]; ok {
		esc(t, code[:len(code)-size])
	} else if t.debug {
		log.Println("Unrecognised Escape:", strconv.QuoteToASCII(code))
	}
}

// enterAltBuffer saves the current screen and cursor, clears the display,
// and enters the alternate screen buffer (used by curses apps).
func (t *Terminal) enterAltBuffer() {
	if t.altBufferActive {
		return
	}
	// Save current grid content (deep copy)
	t.altSavedGrid = make([]widget.TextGridRow, len(t.content.Rows))
	for i, row := range t.content.Rows {
		cells := make([]widget.TextGridCell, len(row.Cells))
		copy(cells, row.Cells)
		t.altSavedGrid[i] = widget.TextGridRow{Cells: cells}
	}
	t.altSavedRow = t.cursorRow
	t.altSavedCol = t.cursorCol
	t.altBufferActive = true
	t.clearScreen()
}

// exitAltBuffer restores the saved screen and cursor from before
// enterAltBuffer was called.
func (t *Terminal) exitAltBuffer() {
	if !t.altBufferActive {
		return
	}
	t.altBufferActive = false
	if t.altSavedGrid != nil {
		// Restore saved grid content
		for i, row := range t.altSavedGrid {
			if i < len(t.content.Rows) {
				t.content.SetRow(i, row)
			}
		}
		// Clear any extra rows beyond the saved content
		for i := len(t.altSavedGrid); i < len(t.content.Rows); i++ {
			t.content.SetRow(i, widget.TextGridRow{})
		}
		t.altSavedGrid = nil
	}
	t.cursorRow = t.altSavedRow
	t.cursorCol = t.altSavedCol
}

func (t *Terminal) clearScreen() {
	t.moveCursor(0, 0)
	t.clearScreenFromCursor()
}

func (t *Terminal) clearScrollback() {
	off := t.rowOffset()
	if off == 0 {
		return
	}
	// Keep only the visible rows
	t.content.Rows = t.content.Rows[off:]
}

func (t *Terminal) clearScreenFromCursor() {
	off := t.rowOffset()
	contentRow := off + t.cursorRow
	row := t.content.Row(contentRow)
	from := t.cursorCol
	if t.cursorCol > len(row.Cells) {
		from = len(row.Cells)
	}
	if from > 0 {
		t.content.SetRow(contentRow, widget.TextGridRow{Cells: row.Cells[:from]})
	} else {
		t.content.SetRow(contentRow, widget.TextGridRow{})
	}

	for i := contentRow + 1; i < off+int(t.config.Rows) && i < len(t.content.Rows); i++ {
		t.content.SetRow(i, widget.TextGridRow{})
	}
}

func (t *Terminal) clearScreenToCursor() {
	off := t.rowOffset()
	contentRow := off + t.cursorRow
	row := t.content.Row(contentRow)
	cells := make([]widget.TextGridCell, t.cursorCol)
	if t.cursorCol < len(row.Cells) {
		cells = append(cells, row.Cells[t.cursorCol:]...)
	}

	t.content.SetRow(contentRow, widget.TextGridRow{Cells: cells})

	for i := off; i < contentRow-1; i++ {
		t.content.SetRow(i, widget.TextGridRow{})
	}
}

func (t *Terminal) handleVT100(code string) {
	switch code {
	case "(A":
		t.g0Charset = charSetAlternate
	case ")A":
		t.g1Charset = charSetAlternate
	case "(B":
		t.g0Charset = charSetANSII
	case ")B":
		t.g1Charset = charSetANSII
	case "(0":
		t.g0Charset = charSetDECSpecialGraphics
	case ")0":
		t.g1Charset = charSetDECSpecialGraphics
	default:
		if t.debug {
			log.Println("Unhandled VT100:", code)
		}
	}
}

func (t *Terminal) moveCursor(row, col int) {
	if t.config.Columns == 0 || t.config.Rows == 0 {
		return
	}
	if col < 0 {
		col = 0
	} else if col >= int(t.config.Columns) {
		col = int(t.config.Columns) - 1
	}

	if row < 0 {
		row = 0
	} else if row >= int(t.config.Rows) {
		row = int(t.config.Rows) - 1
	}

	t.cursorCol = col
	t.cursorRow = row

	if t.cursorMoved != nil {
		t.cursorMoved()
	}
}

func escapeColorMode(t *Terminal, msg string) {
	t.handleColorEscape(msg)
}

func escapeDeleteChars(t *Terminal, msg string) {
	i, _ := strconv.Atoi(msg)
	if i == 0 {
		i = 1
	}

	contentRow := t.rowOffset() + t.cursorRow
	row := t.content.Row(contentRow)
	if t.cursorCol >= len(row.Cells) {
		return
	}
	if room := len(row.Cells) - t.cursorCol; i > room {
		i = room
	}
	right := t.cursorCol + i
	cells := row.Cells[:t.cursorCol]
	if right < len(row.Cells) {
		cells = append(cells, row.Cells[right:]...)
	}

	t.content.SetRow(contentRow, widget.TextGridRow{Cells: cells})
}

// escapeEraseChars handles CSI Ps X (ECH - Erase Character).
// Replaces Ps characters starting at cursor with blanks.
func escapeEraseChars(t *Terminal, msg string) {
	count, _ := strconv.Atoi(msg)
	if count == 0 {
		count = 1
	}
	// there is nothing to erase past the right edge
	if room := int(t.config.Columns) - t.cursorCol; count > room {
		count = room
	}
	if count <= 0 {
		return
	}

	contentRow := t.rowOffset() + t.cursorRow
	row := t.content.Row(contentRow)
	cellStyle := &widget.CustomTextGridStyle{FGColor: t.currentFG, BGColor: t.currentBG}
	// Extend row if cursor is beyond current length
	for len(row.Cells) < t.cursorCol+count {
		row.Cells = append(row.Cells, widget.TextGridCell{Rune: ' ', Style: cellStyle})
	}
	for i := 0; i < count; i++ {
		row.Cells[t.cursorCol+i] = widget.TextGridCell{Rune: ' ', Style: cellStyle}
	}
	t.content.SetRow(contentRow, row)
}

// escapeDeleteLines handles CSI Ps M (DL - Delete Line).
// Deletes Ps lines at cursor, scrolling lines below up within the scroll region.
func escapeDeleteLines(t *Terminal, msg string) {
	lines, _ := strconv.Atoi(msg)
	if lines == 0 {
		lines = 1
	}
	if limit := t.scrollBottom - t.cursorRow + 1; lines > limit {
		lines = limit
	}
	if lines <= 0 {
		return
	}
	off := t.rowOffset()
	for i := off + t.cursorRow; i <= off+t.scrollBottom-lines; i++ {
		t.content.SetRow(i, t.content.Row(i+lines))
	}
	for i := off + t.scrollBottom - lines + 1; i <= off+t.scrollBottom; i++ {
		t.content.SetRow(i, widget.TextGridRow{})
	}
}

// escapeScrollDown handles CSI Ps T (SD - Scroll Down).
// Scrolls the scroll region down by Ps lines, inserting blank lines at the top.
func escapeScrollDown(t *Terminal, msg string) {
	lines, _ := strconv.Atoi(msg)
	if lines == 0 {
		lines = 1
	}
	if limit := t.scrollBottom - t.scrollTop + 1; lines > limit {
		lines = limit
	}
	if lines <= 0 {
		return
	}
	off := t.rowOffset()
	for i := off + t.scrollBottom; i >= off+t.scrollTop+lines; i-- {
		t.content.SetRow(i, t.content.Row(i-lines))
	}
	for i := off + t.scrollTop; i < off+t.scrollTop+lines && i <= off+t.scrollBottom; i++ {
		t.content.SetRow(i, widget.TextGridRow{})
	}
}

// escapeRepeatChar handles CSI Ps b (REP - Repeat).
// Repeats the preceding graphic character Ps times.
func escapeRepeatChar(t *Terminal, msg string) {
	count, _ := strconv.Atoi(msg)
	if count == 0 {
		count = 1
	}
	if t.lastChar == 0 {
		return
	}
	// Past a screenful, a full scrollback and a line, each further line of the same character leaves
	// the content and the cursor unchanged, so whole lines beyond that are skipped.
	cols, rows := int(t.config.Columns), int(t.config.Rows)
	if limit := (cols + 1) * (rows + t.scrollbackMax + 2); count > limit {
		period := cols
		if period == 0 {
			period = 1
		}
		count = limit + (count-limit)%period
	}
	for i := 0; i < count; i++ {
		t.handleOutputChar(t.lastChar)
	}
}

// escapeWindowOps handles CSI Ps;..t (window operations).
// Most are queries or title save/restore — safe to ignore.
func escapeWindowOps(t *Terminal, msg string) {
	switch msg {
	case "14": // report text area size in pixels
		size := t.Size()
		scale := float32(1)
		if c := fyne.CurrentApp().Driver().CanvasForObject(t); c != nil {
			scale = c.Scale()
		}
		t.reply(fmt.Sprintf("[4;%d;%dt", int(size.Height*scale), int(size.Width*scale)))
	case "16": // report cell size in pixels
		cell := t.guessCellSize()
		scale := float32(1)
		if c := fyne.CurrentApp().Driver().CanvasForObject(t); c != nil {
			scale = c.Scale()
		}
		t.reply(fmt.Sprintf("[6;%d;%dt", int(cell.Height*scale), int(cell.Width*scale)))
	case "18": // report text area size in characters
		t.reply(fmt.Sprintf("[8;%d;%dt", t.config.Rows, t.config.Columns))
	default:
		// no-op: title save/restore, window resize, etc.
	}
}

// reply writes a CSI sequence (without the leading ESC) back to the application.
func (t *Terminal) reply(s string) {
	_, _ = t.in.Write(append([]byte{asciiEscape}, s...))
}

// escapeDeviceStatusReport answers DSR queries, most importantly the
// cursor position report (CSI 6 n) that many TUI toolkits wait for.
func escapeDeviceStatusReport(t *Terminal, msg string) {
	private := strings.HasPrefix(msg, "?")
	switch strings.TrimPrefix(msg, "?") {
	case "5": // operating status
		t.reply("[0n")
	case "6": // cursor position
		if private {
			t.reply(fmt.Sprintf("[?%d;%dR", t.cursorRow+1, t.cursorCol+1))
		} else {
			t.reply(fmt.Sprintf("[%d;%dR", t.cursorRow+1, t.cursorCol+1))
		}
	default:
		if t.debug {
			log.Println("Unknown device status report", msg)
		}
	}
}

// escapeRequestMode answers DECRQM (CSI ? Pd $ p / CSI Pd $ p) with the
// state of the requested mode: 0 not recognised, 1 set, 2 reset.
func escapeRequestMode(t *Terminal, msg string) {
	if !strings.HasSuffix(msg, "$") {
		return // "!p" soft reset and friends are not supported
	}
	msg = strings.TrimSuffix(msg, "$")

	private := strings.HasPrefix(msg, "?")
	mode := strings.TrimPrefix(msg, "?")
	state := 0
	set := func(on bool) {
		state = 2
		if on {
			state = 1
		}
	}
	if private {
		switch mode {
		case "1", "12":
			state = 2
		case "7":
			set(!t.disableAutoWrap)
		case "9":
			set(t.onMouseDown != nil)
		case "1000", "1002", "1003":
			set(t.onMouseDown != nil)
		case "1006":
			set(t.sgrMouse)
		case "25":
			set(!t.cursorHidden)
		case "47", "1049":
			set(t.altBufferActive)
		case "2004":
			set(t.bracketedPasteMode)
		}
		t.reply(fmt.Sprintf("[?%s;%d$y", mode, state))
		return
	}

	if mode == "20" {
		set(t.newLineMode)
	}
	t.reply(fmt.Sprintf("[%s;%d$y", mode, state))
}

// escapeQueryVersion answers XTVERSION (CSI > 0 q); the cursor style
// request DECSCUSR (CSI Ps SP q) shares the final byte and is ignored.
func escapeQueryVersion(t *Terminal, msg string) {
	if msg == ">" || msg == ">0" {
		_, _ = t.in.Write([]byte{asciiEscape, 'P', '>', '|'})
		_, _ = t.in.Write([]byte("fyneterm"))
		_, _ = t.in.Write([]byte{asciiEscape, '\\'})
	}
}

func escapeEraseInLine(t *Terminal, msg string) {
	contentRow := t.rowOffset() + t.cursorRow
	mode, _ := strconv.Atoi(msg)
	switch mode {
	case 0:
		row := t.content.Row(contentRow)
		if t.cursorCol >= len(row.Cells) {
			return
		}
		t.content.SetRow(contentRow, widget.TextGridRow{Cells: row.Cells[:t.cursorCol]})
	case 1:
		row := t.content.Row(contentRow)
		if t.cursorCol >= len(row.Cells) {
			return
		}
		cells := make([]widget.TextGridCell, t.cursorCol)
		t.content.SetRow(contentRow, widget.TextGridRow{Cells: append(cells, row.Cells[t.cursorCol:]...)})
	case 2:
		t.content.SetRow(contentRow, widget.TextGridRow{})
	}
}

func escapeEraseInScreen(t *Terminal, msg string) {
	mode, _ := strconv.Atoi(msg)
	switch mode {
	case 0:
		t.clearScreenFromCursor()
	case 1:
		t.clearScreenToCursor()
	case 2:
		t.clearScreen()
	case 3:
		t.clearScrollback()
	}
}

func escapeInsertChars(t *Terminal, msg string) {
	chars, _ := strconv.Atoi(msg)
	if chars == 0 {
		chars = 1
	}
	// cells pushed past the right edge are lost, so only insert what can fit
	cols := int(t.config.Columns)
	if room := cols - t.cursorCol; chars > room {
		chars = room
	}
	if chars <= 0 {
		return
	}

	newCells := make([]widget.TextGridCell, chars)
	cellStyle := &widget.CustomTextGridStyle{FGColor: t.currentFG, BGColor: t.currentBG, TextStyle: fyne.TextStyle{Monospace: true}}
	for i := range newCells {
		newCells[i] = widget.TextGridCell{
			Rune:  ' ',
			Style: cellStyle,
		}
	}

	// rows are only missing while the screen is not yet full, when there is no scrollback offset
	contentRow := t.rowOffset() + t.cursorRow
	for len(t.content.Rows) <= contentRow {
		t.content.Rows = append(t.content.Rows, widget.TextGridRow{})
	}
	row := &t.content.Rows[contentRow]
	for len(row.Cells) < t.cursorCol {
		row.Cells = append(row.Cells, widget.TextGridCell{Rune: ' ', Style: cellStyle})
	}
	row.Cells = append(row.Cells[:t.cursorCol], append(newCells, row.Cells[t.cursorCol:]...)...)
	if len(row.Cells) > cols {
		row.Cells = row.Cells[:cols]
	}
}

func escapeInsertLines(t *Terminal, msg string) {
	rows, _ := strconv.Atoi(msg)
	if rows == 0 {
		rows = 1
	}
	if limit := t.scrollBottom - t.cursorRow + 1; rows > limit {
		rows = limit
	}
	if rows <= 0 {
		return
	}
	off := t.rowOffset()
	i := off + t.scrollBottom
	for ; i > off+t.cursorRow+rows-1; i-- {
		t.content.SetRow(i, t.content.Row(i-rows))
	}
	for ; i >= off+t.cursorRow; i-- {
		t.content.SetRow(i, widget.TextGridRow{})
	}
}

func escapeMoveCursorUp(t *Terminal, msg string) {
	rows, _ := strconv.Atoi(msg)
	if rows == 0 {
		rows = 1
	}
	t.moveCursor(t.cursorRow-rows, t.cursorCol)
}

func escapeMoveCursorDown(t *Terminal, msg string) {
	rows, _ := strconv.Atoi(msg)
	if rows == 0 {
		rows = 1
	}
	t.moveCursor(t.cursorRow+rows, t.cursorCol)
}

func escapeMoveCursorRight(t *Terminal, msg string) {
	cols, _ := strconv.Atoi(msg)
	if cols == 0 {
		cols = 1
	}
	t.moveCursor(t.cursorRow, t.cursorCol+cols)
}

func escapeMoveCursorLeft(t *Terminal, msg string) {
	cols, _ := strconv.Atoi(msg)
	if cols == 0 {
		cols = 1
	}
	t.moveCursor(t.cursorRow, t.cursorCol-cols)
}

func escapeMoveCursorRow(t *Terminal, msg string) {
	row, _ := strconv.Atoi(msg)
	t.moveCursor(row-1, t.cursorCol)
}

func escapeMoveCursorCol(t *Terminal, msg string) {
	col, _ := strconv.Atoi(msg)
	t.moveCursor(t.cursorRow, col-1)
}

func escapePrivateMode(t *Terminal, msg string, enable bool) {
	modes := strings.Split(msg, ";")
	for _, mode := range modes {
		switch mode {
		case "7":
			t.disableAutoWrap = !enable
		case "20":
			t.newLineMode = enable
		case "25":
			t.cursorHidden = !enable
			t.refreshCursor()
		case "9":
			if enable {
				t.onMouseDown = t.handleMouseDownX10
				t.onMouseUp = t.handleMouseUpX10
			} else {
				t.onMouseDown = nil
				t.onMouseUp = nil
			}
		case "1000", "1002", "1003":
			// button events (1002) and all motion (1003) are reported as plain clicks
			if enable {
				t.onMouseDown = t.handleMouseDownV200
				t.onMouseUp = t.handleMouseUpV200
			} else {
				t.onMouseDown = nil
				t.onMouseUp = nil
			}
		case "1006":
			t.sgrMouse = enable
		case "1049":
			t.bufferMode = enable
			if enable {
				t.enterAltBuffer()
			} else {
				t.exitAltBuffer()
			}
		case "1":
			// DECCKM - cursor key mode (application vs normal)
			// Affects what sequences arrow keys send; no display impact
		case "12":
			// ATT610 - cursor blink mode; no display impact
		case "2004":
			t.bracketedPasteMode = enable
		case "47":
			if enable {
				t.enterAltBuffer()
			} else {
				t.exitAltBuffer()
			}
		case "":
			// empty mode, ignore
		default:
			m := "l"
			if enable {
				m = "h"
			}
			if t.debug {
				log.Println("Unknown private escape code", fmt.Sprintf("?%s%s", mode, m))
			}
		}
	}
}

func escapePrivateModeOff(t *Terminal, msg string) {
	escapePrivateMode(t, strings.TrimPrefix(msg, "?"), false)
}

func escapePrivateModeOn(t *Terminal, msg string) {
	escapePrivateMode(t, strings.TrimPrefix(msg, "?"), true)
}

func escapeMoveCursor(t *Terminal, msg string) {
	// both parameters are optional and default to 1, so "5H" is row 5, column 1
	parts := strings.Split(msg, ";")
	row, _ := strconv.Atoi(parts[0])
	if row < 1 {
		row = 1
	}
	col := 1
	if len(parts) >= 2 {
		col, _ = strconv.Atoi(parts[1])
		if col < 1 {
			col = 1
		}
	}

	t.moveCursor(row-1, col-1)
}

func escapeRestoreCursor(t *Terminal, s string) {
	if strings.HasPrefix(s, "?") || strings.HasPrefix(s, ">") || strings.HasPrefix(s, "=") || strings.HasPrefix(s, "<") {
		// kitty keyboard protocol query/push/pop - not supported so no reply
		return
	}
	if s != "" {
		if t.debug {
			log.Println("Corrupt restore cursor escape", s+"u")
		}
		return
	}
	t.moveCursor(t.savedRow, t.savedCol)
}

func escapeSaveCursor(t *Terminal, _ string) {
	t.savedRow = t.cursorRow
	t.savedCol = t.cursorCol
}

func escapeSetScrollArea(t *Terminal, msg string) {
	parts := strings.Split(msg, ";")
	start := 0
	end := int(t.config.Rows) - 1
	if len(parts) == 2 {
		if parts[0] != "" {
			start, _ = strconv.Atoi(parts[0])
			start--
		}
		if parts[1] != "" {
			end, _ = strconv.Atoi(parts[1])
			end--
		}
	}

	rows := int(t.config.Rows)
	if start < 0 {
		start = 0
	}
	if end > rows-1 {
		end = rows - 1
	}
	if start >= end {
		start, end = 0, rows-1
	}
	t.scrollTop = start
	t.scrollBottom = end
}

func escapeScrollUp(t *Terminal, msg string) {
	lines, _ := strconv.Atoi(msg)
	if lines == 0 {
		lines = 1
	}

	// Ensure we are within the scrollable area
	if t.cursorRow < t.scrollTop || t.cursorRow > t.scrollBottom {
		return
	}
	if limit := t.scrollBottom - t.scrollTop + 1; lines > limit {
		lines = limit
	}

	// Calculate new cursor position after scrolling
	newCursorRow := t.cursorRow - lines

	// Make sure we don't scroll above the scroll top
	if newCursorRow < t.scrollTop {
		newCursorRow = t.scrollTop
	}

	// Move cursor to the new position
	t.moveCursor(newCursorRow, t.cursorCol)

	off := t.rowOffset()
	// the alternate screen keeps no history, so it always scrolls in place
	fullScreen := !t.altBufferActive && t.scrollTop == 0 && t.scrollBottom >= int(t.config.Rows)-1
	if fullScreen {
		// Append new rows, keeping old rows as scrollback
		for i := 0; i < lines; i++ {
			t.content.Rows = append(t.content.Rows, widget.TextGridRow{})
		}
		t.trimScrollback()
	} else {
		// Partial scroll region: shift rows within the region
		for i := off + t.scrollTop; i <= off+t.scrollBottom-lines; i++ {
			t.content.SetRow(i, t.content.Row(i+lines))
		}
		for i := off + t.scrollBottom - lines + 1; i <= off+t.scrollBottom; i++ {
			t.content.SetRow(i, widget.TextGridRow{})
		}
	}
}

func trimLeftZeros(s string) string {
	if s == "" {
		return s
	}

	i := 0
	for _, r := range s {
		if r > '0' {
			break
		}
		i++
	}

	return s[i:]
}

func escapePrinterMode(t *Terminal, code string) {
	switch code {
	case "5":
		t.state.printing = true
	case "4":
		t.state.printing = false
		if t.printData != nil {
			if t.printer != nil {
				// spool the printer
				t.printer.Print(t.printData)
			} else if t.debug {
				log.Println("Print data was received but no printer has been set")
			}
		}
		t.printData = nil
	default:
		if t.debug {
			log.Println("Unknown printer mode", code)
		}
	}
}

func escapeDeviceAttribute(t *Terminal, code string) {
	if len(code) == 0 { // query
		_, _ = t.in.Write([]byte{asciiEscape})
		_, _ = t.in.Write([]byte("[?2;22c")) // printer; color
		return
	}

	if t.debug {
		switch code[0] {
		case '>':
			log.Println("Unhandled secondary device attribute", code[1:])
		case '=':
			log.Println("Unhandled tertiary device attribute", code[1:])
		default:
			log.Println("Unknown device attribute", code)
		}
	}
}
