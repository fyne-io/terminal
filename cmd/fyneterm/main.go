package main

import (
	"embed"
	"flag"
	"fmt"
	"image/color"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/FyshOS/fancyfs"
	"github.com/fyne-io/terminal"
	"github.com/fyne-io/terminal/cmd/fyneterm/data"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
)

//go:embed translation
var translations embed.FS

func termTitle() string {
	return lang.L("Title")
}

func guessCellSize(th *termTheme) fyne.Size {
	cell := canvas.NewText("M", color.White)
	cell.TextStyle.Monospace = true

	min := cell.MinSize()
	scale := th.fontSize / theme.TextSize()
	return fyne.NewSize(float32(math.Round(float64(min.Width*scale))), float32(math.Round(float64(min.Height*scale))))
}

// splitCommand separates "-e program [args...]" from the end of the command line arguments.
// Everything after -e is the program to run in place of the shell and its arguments, untouched,
// which is how x-terminal-emulator and xterm behave.
func splitCommand(args []string) (rest, command []string) {
	for i, arg := range args {
		switch arg {
		case "--": // only directories follow
			return args, nil
		case "-e":
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "Show terminal debug messages")
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		_, _ = fmt.Fprintf(out, "Usage: %s [options] [directory] [-e program [args...]]\n", os.Args[0])
		flag.PrintDefaults()
		_, _ = fmt.Fprintln(out, "  -e program [args...]\n    \tRun a program instead of the shell, must be the last option")
	}
	args, command := splitCommand(os.Args[1:])
	_ = flag.CommandLine.Parse(args) // exits on error
	if command != nil {
		if len(command) == 0 {
			fmt.Fprintln(os.Stderr, "-e needs a program to run")
			os.Exit(2)
		}
		if _, err := exec.LookPath(command[0]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(127)
		}
	}

	_ = lang.AddTranslationsFS(translations, "translation")

	a := app.New()
	a.SetIcon(data.Icon)
	w, _, _ := buildTerminalWindow(a, debug, true, command)
	w.ShowAndRun()
}

func findTerminal(item *container.TabItem) *terminal.Terminal {
	override := item.Content.(*container.ThemeOverride)
	stack := override.Content.(*fyne.Container)
	for _, obj := range stack.Objects {
		if t, ok := obj.(*terminal.Terminal); ok {
			return t
		}
	}
	return nil
}

func newTerminalWindow(a fyne.App, debug bool) fyne.Window {
	w, _, _ := buildTerminalWindow(a, debug, true, nil)
	return w
}

// buildTerminalWindow constructs the terminal window and returns the window,
// its DocTabs and the updateView callback so the tab/resize behaviour can be
// exercised from tests.
// If command is set the first tab runs it in place of the shell.
func buildTerminalWindow(a fyne.App, debug, runShell bool, command []string) (fyne.Window, *container.DocTabs, func(bool)) {
	w := a.NewWindow(termTitle())
	w.SetPadded(false)
	th := newTermTheme()

	var wrapper *fyne.Container
	tabs := container.NewDocTabs()
	// dirs tracks the working directory of each tab so new tabs can open in the same place
	dirs := make(map[*container.TabItem]string)

	// updateView swaps between showing DocTabs (2+ tabs) or the
	// single tab's content directly (1 tab, no tab bar visible).
	// It adjusts the window height to compensate for the tab bar.
	updateView := func(adding bool) {
		barHeight := tabs.MinSize().Height - tabs.Selected().Content.MinSize().Height
		size := w.Canvas().Size()
		if !adding && len(tabs.Items) == 1 {
			wrapper.Objects = []fyne.CanvasObject{tabs.Items[0].Content}
			w.Resize(fyne.NewSize(size.Width, size.Height-barHeight))
		} else if adding && len(tabs.Items) == 2 {
			wrapper.Objects = []fyne.CanvasObject{tabs}
			w.Resize(fyne.NewSize(size.Width, size.Height+barHeight))
		} else {
			wrapper.Objects = []fyne.CanvasObject{tabs}
		}
		wrapper.Refresh()
	}

	firstTab := newTab(tabs, dirs, updateView, debug, th, w, a, runShell, command)
	tabs.Append(firstTab)
	tabs.CreateTab = func() *container.TabItem {
		tab := newTab(tabs, dirs, updateView, debug, th, w, a, true, nil)
		w.Canvas().Focus(findTerminal(tab))
		return tab
	}

	tabs.OnClosed = func(item *container.TabItem) {
		findTerminal(item).Close()
		delete(dirs, item)
		if len(tabs.Items) == 0 {
			w.Close()
			return
		}
		updateView(false)
	}

	tabs.OnSelected = func(item *container.TabItem) {
		if item.Text == "" || item.Text == termTitle() {
			w.SetTitle(termTitle())
		} else {
			w.SetTitle(termTitle() + ": " + item.Text)
		}
		w.Canvas().Focus(findTerminal(item))
	}

	// Start in single-tab mode (no tab bar visible)
	wrapper = container.NewStack(firstTab.Content)
	w.SetContent(wrapper)

	cellSize := guessCellSize(th)
	w.Resize(fyne.NewSize(cellSize.Width*80, cellSize.Height*24))

	w.Canvas().Focus(findTerminal(firstTab))

	return w, tabs, updateView
}

// currentDir returns the working directory of the selected tab,
// or an empty string if it is not known or no longer exists.
func currentDir(tabs *container.DocTabs, dirs map[*container.TabItem]string) string {
	pwd := dirs[tabs.Selected()]
	if pwd == "" {
		return ""
	}
	if info, err := os.Stat(pwd); err != nil || !info.IsDir() {
		return ""
	}
	return pwd
}

func newTab(tabs *container.DocTabs, dirs map[*container.TabItem]string, refresh func(bool), debug bool, th *termTheme, w fyne.Window, a fyne.App, runShell bool, command []string) *container.TabItem {
	bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	img := canvas.NewImageFromResource(data.FyneLogo)
	img.FillMode = canvas.ImageFillContain
	img.Translucency = 0.8

	setDir := func(pwd string) {
		ff, err := fancyfs.DetailsForFolder(storage.NewFileURI(pwd))
		if ff == nil || err != nil {
			if err != nil && err != fancyfs.ErrNoMetadata {
				fyne.LogError("Could not read dir metadata", err)
			}

			img.File = ""
			img.Resource = data.FyneLogo
			img.Image = nil
			img.FillMode = canvas.ImageFillContain
			img.Refresh()
			return
		}

		if ff.BackgroundURI != nil {
			img.File = ff.BackgroundURI.Path()
		} else {
			img.File = ""
		}

		homeStr, _ := os.UserHomeDir()
		if pwd == "" || pwd == homeStr {
			img.Resource = data.FyneLogo
		} else {
			img.Resource = ff.BackgroundResource
		}
		img.FillMode = ff.BackgroundFill
		img.Refresh()
	}

	t := terminal.New()
	t.SetDebug(debug)
	startDir := currentDir(tabs, dirs)
	if startDir != "" {
		t.SetStartDir(startDir)
		setDir(startDir)
	} else if flag.NArg() >= 1 {
		s, err := filepath.Abs(flag.Arg(0))
		if err == nil {
			startDir = s
			t.SetStartDir(s)
			setDir(s)
		}
	} else {
		wd, err := os.Getwd()
		if err == nil {
			setDir(wd)
			if len(command) > 0 { // a program runs where we were started, as with other terminals
				startDir = wd
				t.SetStartDir(wd)
			}
		}
	}

	a.Settings().AddListener(func(s fyne.Settings) {
		bg.FillColor = theme.Color(theme.ColorNameBackground)
		bg.Refresh()
	})

	sizeOverride := container.NewThemeOverride(container.NewStack(bg, img, t), th)
	tabItem := container.NewTabItem(termTitle(), sizeOverride)
	dirs[tabItem] = startDir

	var listen chan terminal.Config
	if runShell {
		listen = make(chan terminal.Config)
		go func() {
			for config := range listen {
				fyne.Do(func() {
					title := config.Title
					if title == "" {
						tabItem.Text = termTitle()
					} else {
						tabItem.Text = title
					}
					if len(tabs.Items) > 1 {
						tabs.Refresh()
					}

					if tabs.Selected() == tabItem {
						if title == "" {
							w.SetTitle(termTitle())
						} else {
							w.SetTitle(termTitle() + ": " + title)
						}
					}

					setDir(config.PWD)
					if _, ok := dirs[tabItem]; ok && config.PWD != "" {
						dirs[tabItem] = config.PWD
					}
				})
			}
		}()
		t.AddListener(listen)
	}

	// New window shortcut
	newWin := func(_ fyne.Shortcut) {
		w := newTerminalWindow(a, debug)
		w.Show()
	}
	t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyN, Modifier: fyne.KeyModifierControl | fyne.KeyModifierShift}, newWin)
	if runtime.GOOS == "darwin" {
		t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyN, Modifier: fyne.KeyModifierSuper}, newWin)
	}

	// New tab shortcut
	newTabShortcut := func(_ fyne.Shortcut) {
		item := newTab(tabs, dirs, refresh, debug, th, w, a, true, nil)
		tabs.Append(item)
		tabs.Select(item)
		refresh(true)
		w.Canvas().Focus(findTerminal(item))
	}
	t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyT, Modifier: fyne.KeyModifierControl | fyne.KeyModifierShift}, newTabShortcut)
	if runtime.GOOS == "darwin" {
		t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyT, Modifier: fyne.KeyModifierSuper}, newTabShortcut)
	}

	// Font size shortcuts
	refreshAllTabs := func() {
		for _, item := range tabs.Items {
			item.Content.Refresh()
		}
	}
	t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyEqual, Modifier: fyne.KeyModifierShortcutDefault | fyne.KeyModifierShift},
		func(_ fyne.Shortcut) {
			th.fontSize++
			refreshAllTabs()
		})
	t.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyMinus, Modifier: fyne.KeyModifierShortcutDefault},
		func(_ fyne.Shortcut) {
			th.fontSize--
			refreshAllTabs()
		})

	if runShell {
		go func() {
			var err error
			if len(command) > 0 {
				err = t.RunLocalCommand(command[0], command[1:]...)
			} else {
				err = t.RunLocalShell()
			}
			if err != nil {
				fyne.LogError("Failure in terminal", err)
			}
			t.RemoveListener(listen)
			fyne.Do(func() {
				if _, ok := dirs[tabItem]; !ok {
					return
				}
				delete(dirs, tabItem)
				tabs.Remove(tabItem)
				if len(tabs.Items) == 0 {
					w.Close()
					return
				}
				refresh(false)
				w.Canvas().Focus(findTerminal(tabs.Selected()))
			})
		}()
	}

	return tabItem
}
