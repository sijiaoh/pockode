package shell

import (
	"os"
	"time"
)

// Windows has no Shells in v1 (docs/shell.md, "Platforms"): ConPTY is its
// own project, there is no bash or zsh by default and no termios to poll.
// These keep the package's types compiling; spawnPTY refuses, so nothing
// else here is ever reached.

// Supported: Shells run on this platform.
const Supported = false

type ptyProcess struct {
	master *os.File
}

func spawnPTY(string, []string, string, func([]string) []string, []*os.File) (*ptyProcess, error) {
	return nil, ErrUnsupportedPlatform
}

func (p *ptyProcess) foreground() (int, error)                     { return 0, ErrUnsupportedPlatform }
func (p *ptyProcess) masked() (bool, error)                        { return false, ErrUnsupportedPlatform }
func (p *ptyProcess) groupLeader(int) (procInfo, error)            { return procInfo{}, ErrUnsupportedPlatform }
func (p *ptyProcess) runsShell(procInfo) (bool, error)             { return false, ErrUnsupportedPlatform }
func (p *ptyProcess) strayGroup(time.Time, time.Time) (int, error) { return 0, ErrUnsupportedPlatform }
func (p *ptyProcess) close()                                       {}
func (p *ptyProcess) pid() int                                     { return 0 }
func (p *ptyProcess) flushInput() error                            { return ErrUnsupportedPlatform }
func (p *ptyProcess) waitInputRead(time.Duration)                  {}
func (p *ptyProcess) wait() (*os.ProcessState, error) {
	return nil, ErrUnsupportedPlatform
}

func killGroup(int) error             { return ErrUnsupportedPlatform }
func hangupGroup(int) error           { return ErrUnsupportedPlatform }
func interruptGroup(int) error        { return ErrUnsupportedPlatform }
func groupExists(int) bool            { return false }
func exitStatus(*os.ProcessState) int { return -1 }
