package shell

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// openPTY opens a new PTY master, close-on-exec and non-blocking so a Read
// on it goes through the poller and ends when it is closed, and returns it
// with the slave's path.
func openPTY() (*os.File, string, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", err
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(fd)
		return nil, "", err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(fd)
		return nil, "", err
	}
	return os.NewFile(uintptr(fd), "/dev/ptmx"), "/dev/pts/" + strconv.Itoa(n), nil
}

func flushTerminalInput(fd int) error {
	return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH)
}

func inputQueued(fd int) (int, error) {
	return unix.IoctlGetInt(fd, unix.TIOCINQ)
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TCGETS)
}

// processInfo reads /proc/<pid>/stat.
func processInfo(pid int) (procInfo, error) {
	up, err := uptime()
	if err != nil {
		return procInfo{}, err
	}
	return readStat(pid, up)
}

// processRunnable reports whether pid is running or ready to run, rather
// than waiting.
func processRunnable(pid int) (bool, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false, err
	}
	// The state follows comm, which may hold anything.
	s := string(b)
	end := strings.LastIndexByte(s, ')')
	if end < 0 || len(s) < end+3 {
		return false, fmt.Errorf("/proc/%d/stat: %q", pid, s)
	}
	return s[end+2] == 'R', nil
}

// childProcesses lists the processes whose parent is ppid.
func childProcesses(ppid int) ([]procInfo, error) {
	up, err := uptime()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var children []procInfo
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		// An error is a process that has exited since the listing.
		if p, err := readStat(pid, up); err == nil && p.ppid == ppid {
			children = append(children, p)
		}
	}
	return children, nil
}

// bootClock pairs the time since boot with the time it was read at.
type bootClock struct {
	since time.Duration
	at    time.Time
}

func uptime() (bootClock, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return bootClock{}, err
	}
	at := time.Now()
	secs, err := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
	if err != nil {
		return bootClock{}, fmt.Errorf("/proc/uptime: %w", err)
	}
	return bootClock{time.Duration(secs * float64(time.Second)), at}, nil
}

// readStat reads /proc/<pid>/stat. A process's start is in clock ticks since
// boot, which /proc counts at USER_HZ, 100 on every architecture Go builds
// for; it is placed in time against up, to within a tick or two.
func readStat(pid int, up bootClock) (procInfo, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procInfo{}, err
	}
	// pid (comm) state ppid pgrp ... starttime: comm may hold anything, so
	// the fields are counted from its closing parenthesis.
	s := string(b)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return procInfo{}, fmt.Errorf("/proc/%d/stat: %q", pid, s)
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 20 {
		return procInfo{}, fmt.Errorf("/proc/%d/stat: %q", pid, s)
	}
	ppid, err1 := strconv.Atoi(f[1])
	pgrp, err2 := strconv.Atoi(f[2])
	ticks, err3 := strconv.ParseUint(f[19], 10, 64)
	if err := errors.Join(err1, err2, err3); err != nil {
		return procInfo{}, fmt.Errorf("/proc/%d/stat: %w", pid, err)
	}
	start := time.Duration(ticks) * time.Second / 100
	return procInfo{
		pid:     pid,
		ppid:    ppid,
		pgrp:    pgrp,
		name:    s[open+1 : end],
		started: up.at.Add(start - up.since),
		zombie:  f[0] == "Z",
	}, nil
}
