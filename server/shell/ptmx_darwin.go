package shell

import (
	"os"
	"syscall"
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
