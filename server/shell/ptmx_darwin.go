package shell

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openPTY opens a new PTY master, close-on-exec and non-blocking so a Read
// on it goes through the poller and ends when it is closed, and returns it
// with the slave's path. It is posix_openpt, grantpt, unlockpt and ptsname,
// which macOS implements with these ioctls.
func openPTY() (*os.File, string, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", err
	}
	name, err := grantPTY(fd)
	if err != nil {
		unix.Close(fd)
		return nil, "", err
	}
	return os.NewFile(uintptr(fd), "/dev/ptmx"), name, nil
}

func grantPTY(fd int) (string, error) {
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return "", err
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return "", err
	}
	// TIOCPTYGNAME fills a 128-byte buffer (sys/ttycom.h); x/sys has no
	// wrapper for it.
	var buf [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(buf[:]), nil
}

// fread is FREAD from sys/fcntl.h, which x/sys does not define: TIOCFLUSH
// with it is tcflush(fd, TCIFLUSH).
const fread = 0x0001

func flushTerminalInput(fd int) error {
	return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, fread)
}

// fionread is FIONREAD from sys/filio.h, _IOR('f', 127, int), which x/sys
// does not define for darwin.
const fionread = 0x4004667f

func inputQueued(fd int) (int, error) {
	return unix.IoctlGetInt(fd, fionread)
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TIOCGETA)
}

// processInfo reads the kernel's record of pid.
func processInfo(pid int) (procInfo, error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return procInfo{}, err
	}
	return kinfoProcess(k), nil
}

// processRunnable reports whether pid is running or ready to run, rather
// than waiting. That comes from its threads: the kernel's record says SRUN
// for every live process. Another user's process refuses it.
func processRunnable(pid int) (bool, error) {
	var t procTaskInfo
	if err := procPIDInfo(pid, procPIDTaskInfo, unsafe.Pointer(&t), unsafe.Sizeof(t)); err != nil {
		return false, fmt.Errorf("proc_pidinfo %d: %w", pid, err)
	}
	return t.NumRunning > 0, nil
}

// procTaskInfo is struct proc_taskinfo, from <sys/proc_info.h>.
type procTaskInfo struct {
	VirtualSize, ResidentSize          uint64
	TotalUser, TotalSystem             uint64
	ThreadsUser, ThreadsSystem         uint64
	Policy, Faults, Pageins, CowFaults int32
	MessagesSent, MessagesReceived     int32
	SyscallsMach, SyscallsUnix, Csw    int32
	ThreadNum, NumRunning, Priority    int32
}

// From <sys/proc_info.h>: the proc_info call number that libproc's
// proc_pidinfo makes, and its PROC_PIDTASKINFO flavor.
const (
	procInfoCallPIDInfo = 2
	procPIDTaskInfo     = 4
)

// procPIDInfo is libproc's proc_pidinfo, which x/sys/unix does not wrap.
func procPIDInfo(pid, flavor int, buf unsafe.Pointer, size uintptr) error {
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid), uintptr(flavor), 0, uintptr(buf), size)
	if errno != 0 {
		return errno
	}
	if n != size {
		return fmt.Errorf("%d bytes of %d", n, size)
	}
	return nil
}

// childProcesses lists the processes whose parent is ppid.
func childProcesses(ppid int) ([]procInfo, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	var children []procInfo
	for i := range all {
		if int(all[i].Eproc.Ppid) == ppid {
			children = append(children, kinfoProcess(&all[i]))
		}
	}
	return children, nil
}

// zombieState is SZOMB, from <sys/proc.h>.
const zombieState = 5

func kinfoProcess(k *unix.KinfoProc) procInfo {
	return procInfo{
		pid:     int(k.Proc.P_pid),
		ppid:    int(k.Eproc.Ppid),
		pgrp:    int(k.Eproc.Pgid),
		name:    unix.ByteSliceToString(k.Proc.P_comm[:]),
		started: time.Unix(k.Proc.P_starttime.Sec, int64(k.Proc.P_starttime.Usec)*int64(time.Microsecond)),
		zombie:  k.Proc.P_stat == zombieState,
	}
}
