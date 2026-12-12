//go:build !windows

package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Supported: Shells run on this platform.
const Supported = true

// ptyProcess is a shell running in a pseudo-terminal.
type ptyProcess struct {
	master    *os.File
	slaveName string
	cmd       *exec.Cmd
	// closed is set when the master is closed: the slave's name may then go
	// to another terminal, which waitInputRead and flushInput must not open.
	closed atomic.Bool
}

// close closes the master, hanging the terminal up.
func (p *ptyProcess) close() {
	p.closed.Store(true)
	p.master.Close()
}

// openSlave opens the terminal from the slave side, while it is still ours.
func (p *ptyProcess) openSlave() (int, error) {
	if p.closed.Load() {
		return -1, os.ErrClosed
	}
	return unix.Open(p.slaveName, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
}

// spawnPTY starts path in a new PTY of ptyCols × ptyRows, as a session
// leader with the PTY as its controlling terminal and a process group of its
// own. env is built on top of the Cmd's own Environ by addEnv, so PWD
// matches dir.
//
// extra become the child's descriptors 3 and on.
func spawnPTY(path string, args []string, dir string, addEnv func([]string) []string, extra []*os.File) (*ptyProcess, error) {
	master, slaveName, err := openPTY()
	if err != nil {
		return nil, fmt.Errorf("open a pty: %w", err)
	}
	p := &ptyProcess{master: master, slaveName: slaveName}
	slave, err := os.OpenFile(slaveName, os.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, fmt.Errorf("open %s: %w", slaveName, err)
	}
	// Ours is closed once the child has its own: with it open, the master
	// would never see the terminal hang up.
	defer slave.Close()
	// On the slave: macOS refuses it on a master whose slave is not open.
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: ptyRows, Col: ptyCols}); err != nil {
		master.Close()
		return nil, fmt.Errorf("set the pty size: %w", err)
	}

	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = addEnv(cmd.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.ExtraFiles = extra
	// Ctty is a descriptor number in the child: its stdin, the slave.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	p.cmd = cmd
	return p, nil
}

// control runs f on the master's descriptor. It goes through SyscallConn
// rather than Fd, which would put the descriptor in blocking mode and stop
// Close from ending a Read.
func (p *ptyProcess) control(f func(fd int) error) error {
	raw, err := p.master.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := raw.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}

// foreground is the PTY's foreground process group (tcgetpgrp).
func (p *ptyProcess) foreground() (int, error) {
	var pgrp int
	err := p.control(func(fd int) error {
		var err error
		pgrp, err = unix.IoctlGetInt(fd, unix.TIOCGPGRP)
		return err
	})
	return pgrp, err
}

// groupLeader is the process leading group pgrp, or, once it has exited, the
// first of the shell's children left in the group: a pipeline's first command
// can end before the rest do.
func (p *ptyProcess) groupLeader(pgrp int) (procInfo, error) {
	if leader, err := processInfo(pgrp); err == nil && !leader.zombie {
		return leader, nil
	}
	children, err := childProcesses(p.pid())
	if err != nil {
		return procInfo{}, err
	}
	var first *procInfo
	for i, c := range children {
		if c.pgrp != pgrp || c.zombie {
			continue
		}
		if first == nil || c.started.Before(first.started) || c.started.Equal(first.started) && c.pid < first.pid {
			first = &children[i]
		}
	}
	if first == nil {
		return procInfo{}, fmt.Errorf("process group %d: %w", pgrp, unix.ESRCH)
	}
	return *first, nil
}

// runsShell reports whether pr still runs the shell's program: a process the
// shell forked for a command, before it execs the command — or a shell of
// its own, which cannot be told apart by this. An error is a shell that has
// exited.
func (p *ptyProcess) runsShell(pr procInfo) (bool, error) {
	shell, err := processInfo(p.pid())
	if err != nil {
		return false, err
	}
	return pr.name == shell.name, nil
}

// strayGroup is the process group of the newest command the shell started
// between from and to that runs in a group of its own without holding the
// terminal, while the shell waits: a process the shell forked, which exec'd
// its program and leads its group. 0 when there is none. An error is a shell
// that has exited, or a process table that could not be read.
func (p *ptyProcess) strayGroup(from, to time.Time) (int, error) {
	shell, err := processInfo(p.pid())
	if err != nil {
		return 0, err
	}
	runnable, err := processRunnable(p.pid())
	if err != nil {
		return 0, err
	}
	if runnable {
		// A shell cut short as it forked waits for the command; one still
		// running the line ran the user's trap, and its new jobs are not
		// what the Ctrl-C was for.
		return 0, nil
	}
	children, err := childProcesses(p.pid())
	if err != nil {
		return 0, err
	}
	var newest *procInfo
	for i, c := range children {
		if c.pgrp != c.pid || c.zombie || c.started.Before(from) || c.started.After(to) {
			continue
		}
		// Two started within one tick: the later fork has the higher pid,
		// short of the pids wrapping around.
		if newest == nil || c.started.After(newest.started) || c.started.Equal(newest.started) && c.pid > newest.pid {
			newest = &children[i]
		}
	}
	if newest == nil || newest.name == shell.name {
		// A forked copy that has not exec'd yet is looked at again at the
		// next poll; an older job is not what the Ctrl-C was for.
		return 0, nil
	}
	fg, err := p.foreground()
	if err != nil || fg == newest.pgrp {
		return 0, err
	}
	return newest.pgrp, nil
}

// masked reports ECHO off with ICANON on: a program reading a line it does
// not want shown. tcgetattr on the master reflects the flags the child set
// on its side, on macOS and Linux alike.
func (p *ptyProcess) masked() (bool, error) {
	var t *unix.Termios
	err := p.control(func(fd int) error {
		var err error
		t, err = getTermios(fd)
		return err
	})
	if err != nil {
		return false, err
	}
	return t.Lflag&unix.ECHO == 0 && t.Lflag&unix.ICANON != 0, nil
}

func (p *ptyProcess) pid() int { return p.cmd.Process.Pid }

// waitInputRead waits until whatever reads the terminal has taken in
// everything written to it, polling: there is no event for it. It gives up
// once nothing has been read for stall, so a reader that is slow but reading
// is waited for however long it takes. An error ends the wait — the terminal
// is being closed.
func (p *ptyProcess) waitInputRead(stall time.Duration) {
	fd, err := p.openSlave()
	if err != nil {
		return
	}
	defer unix.Close(fd)
	last, deadline := -1, time.Now().Add(stall)
	for {
		n, err := inputQueued(fd)
		if err != nil || n == 0 || p.closed.Load() {
			return
		}
		if n != last {
			last, deadline = n, time.Now().Add(stall)
		} else if time.Now().After(deadline) {
			return
		}
		time.Sleep(inputPollInterval)
	}
}

// flushInput discards what is waiting in the terminal's input queue, as the
// line discipline does on Ctrl-C. It is done from the slave side, which is
// what the queue belongs to; ours was closed after the start, so it is opened
// again for this.
func (p *ptyProcess) flushInput() error {
	fd, err := p.openSlave()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return flushTerminalInput(fd)
}

// killGroup sends SIGKILL to a process group. A group that is gone is not
// an error: it is what the caller was after.
func killGroup(pgid int) error {
	return signalGroup(pgid, unix.SIGKILL)
}

func interruptGroup(pgid int) error {
	return signalGroup(pgid, unix.SIGINT)
}

func hangupGroup(pgid int) error {
	return signalGroup(pgid, unix.SIGHUP)
}

func signalGroup(pgid int, sig unix.Signal) error {
	if pgid <= 0 {
		return nil
	}
	if err := unix.Kill(-pgid, sig); err != nil && !errors.Is(err, unix.ESRCH) {
		return err
	}
	return nil
}

// groupExists reports whether any process is left in a process group.
func groupExists(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := unix.Kill(-pgid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// exitStatus is the shell's status as a shell would report it: the exit
// code, or 128 plus the signal that killed it.
func exitStatus(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}

// wait reaps the shell.
func (p *ptyProcess) wait() (*os.ProcessState, error) {
	err := p.cmd.Wait()
	if p.cmd.ProcessState == nil {
		return nil, err
	}
	return p.cmd.ProcessState, nil
}
