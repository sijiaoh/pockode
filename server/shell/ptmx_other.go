//go:build !windows && !darwin && !linux

package shell

import (
	"os"

	"golang.org/x/sys/unix"
)

// Shells are built for macOS and Linux only (docs/shell.md, "Platforms").

func openPTY() (*os.File, string, error) { return nil, "", ErrUnsupportedPlatform }

func flushTerminalInput(int) error { return ErrUnsupportedPlatform }

func inputQueued(int) (int, error) { return 0, ErrUnsupportedPlatform }

func getTermios(int) (*unix.Termios, error) { return nil, ErrUnsupportedPlatform }

func processInfo(int) (procInfo, error) { return procInfo{}, ErrUnsupportedPlatform }

func childProcesses(int) ([]procInfo, error) { return nil, ErrUnsupportedPlatform }

func processRunnable(int) (bool, error) { return false, ErrUnsupportedPlatform }
