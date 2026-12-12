package terminal

import (
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/ActiveState/termtest/conpty"
)

func (t *Terminal) updatePTYSize() {
	if t.pty == nil { // during load
		return
	}
	_ = t.pty.(*conpty.ConPty).Resize(uint16(t.config.Columns), uint16(t.config.Rows))
}

// hangup does nothing on Windows, closing the console will end its processes.
func (t *Terminal) hangup() {
}

func (t *Terminal) startPTY() (io.WriteCloser, io.Reader, io.Closer, error) {
	cpty, err := conpty.New(80, 25)
	if err != nil {
		return nil, nil, nil, err
	}

	path := "C:\\WINDOWS\\System32\\WindowsPowerShell\\v1.0\\powershell.exe"
	argv := []string{}
	if len(t.command) > 0 {
		path, err = exec.LookPath(t.command[0])
		if err != nil {
			return nil, nil, nil, err
		}
		if path, err = filepath.Abs(path); err != nil { // Spawn resolves a relative path against Dir
			return nil, nil, nil, err
		}
		argv = t.command
	}

	pid, _, err := cpty.Spawn(
		path,
		argv,
		&syscall.ProcAttr{
			Env: os.Environ(),
			Dir: t.startingDir(),
		},
	)
	if err != nil {
		return nil, nil, nil, err
	}

	t.cmd = &exec.Cmd{}
	t.cmd.Dir = t.startingDir()
	process, err := os.FindProcess(pid)
	if err != nil {
		return nil, nil, nil, err
	}
	go func() {
		ps, err := process.Wait()
		if err != nil {
			log.Fatalf("Error waiting for process: %v", err)
		}
		t.cmd.ProcessState = ps
		if t.pty != nil {
			t.pty = nil
			_ = cpty.Close()
		}
	}()

	return cpty.InPipe(), cpty.OutPipe(), cpty, nil
}
