package logger

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxSize    = 10 << 20
	defaultMaxBackups = 5
	// How long a failed rotation waits before the next try. A rename refused
	// because another process still holds the file (Windows) is unlikely to
	// succeed on the very next line, and each try costs a reopen and a report.
	rotateRetryInterval = time.Minute
	// UTC, so names sort in the order they were rotated across DST changes.
	// Milliseconds, so two rotations within a second never share a name.
	backupTimeLayout = "20060102T150405.000"
)

// File is the log file slog writes to. It appends only, until StartRotating:
// then a write that would take it past its size limit first renames it to a
// timestamped backup beside it and starts a fresh one at the same path, so the
// configured path always names the current log.
//
// Only the process holding the data-directory lock may rotate. A server
// refused the lock still appends to the same file to say why; were it to
// rotate too, the two would rename the file out from under each other.
type File struct {
	path       string
	maxSize    int64
	maxBackups int
	now        func() time.Time
	rename     func(oldpath, newpath string) error
	// report receives rotation failures, called without fileMu held. It may
	// write to this File again: a failed rotation is not retried until
	// retryAt, so that write appends and returns.
	report func(error)

	fileMu   sync.Mutex
	f        *os.File
	size     int64
	rotating bool
	retryAt  time.Time
}

func openFile(path string) (*File, error) {
	w := &File{
		path:       path,
		maxSize:    defaultMaxSize,
		maxBackups: defaultMaxBackups,
		now:        time.Now,
		rename:     os.Rename,
		report:     reportToStderr,
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func reportToStderr(err error) {
	fmt.Fprintf(os.Stderr, "log rotation failed: %v\n", err)
}

// reportThrough reports rotation failures on stderr and in the log itself:
// stderr alone is not enough, since a cluster's nodes run with it discarded.
//
// The log line is written from a goroutine of its own because the failure is
// found inside a write slog's handler makes while holding its own lock; logging
// through that handler there and then would wait on that lock forever. The
// goroutine's write cannot rotate again and loop: the failed rotation is not
// retried until retryAt.
func reportThrough(log *slog.Logger) func(error) {
	return func(err error) {
		reportToStderr(err)
		go log.Error("log rotation failed", "error", err)
	}
}

// StartRotating lets the file rotate from now on. Call it once the
// data-directory lock is held. Nil-safe, so a caller logging to stdout need
// not check.
func (w *File) StartRotating() {
	if w == nil {
		return
	}
	w.fileMu.Lock()
	defer w.fileMu.Unlock()
	w.rotating = true
	// A refused server may have appended since this one opened the file.
	if w.f != nil {
		if info, err := w.f.Stat(); err == nil {
			w.size = info.Size()
		}
	}
}

func (w *File) Write(p []byte) (int, error) {
	w.fileMu.Lock()
	rotateErr := w.rotateIfDue(len(p))
	n, err := w.write(p)
	w.fileMu.Unlock()
	if rotateErr != nil {
		w.report(rotateErr)
	}
	return n, err
}

func (w *File) write(p []byte) (int, error) {
	if w.f == nil {
		// Reopening failed after a rotation; try again rather than give up on
		// the file for the rest of the process's life.
		if err := w.open(); err != nil {
			// Not reported through report: that would write here again and
			// fail the same way. The line itself goes to stderr instead.
			_, _ = os.Stderr.Write(p)
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *File) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.f, w.size = f, info.Size()
	return nil
}

func (w *File) rotateIfDue(next int) error {
	if !w.rotating || w.f == nil || w.size == 0 || w.size+int64(next) <= w.maxSize {
		return nil
	}
	now := w.now()
	if now.Before(w.retryAt) {
		return nil
	}
	err := w.rotate(now)
	if err != nil {
		w.retryAt = now.Add(rotateRetryInterval)
	}
	return err
}

// rotate closes the file before renaming it, since Windows refuses to rename
// a file that is open. The rename is a single try, not filestore.Rename's
// patient retries: every caller of slog waits on fileMu meanwhile, and the
// retry is the next rotation attempt instead. Whatever happens, it leaves the
// path reopened for the write that follows, so a failed rotation costs no line.
func (w *File) rotate(now time.Time) error {
	closeErr := w.f.Close()
	w.f = nil
	renameErr := w.rename(w.path, w.backupPath(now))
	if err := w.open(); err != nil {
		return fmt.Errorf("reopen %s after rotating: %w", w.path, errors.Join(closeErr, renameErr, err))
	}
	if renameErr != nil {
		return fmt.Errorf("rotate %s, still writing to it: %w", w.path, renameErr)
	}
	return w.prune()
}

func (w *File) backupPrefixSuffix() (prefix, suffix string) {
	base := filepath.Base(w.path)
	suffix = filepath.Ext(base)
	return strings.TrimSuffix(base, suffix) + "-", suffix
}

func (w *File) backupPath(now time.Time) string {
	prefix, suffix := w.backupPrefixSuffix()
	return filepath.Join(filepath.Dir(w.path), prefix+now.UTC().Format(backupTimeLayout)+suffix)
}

// prune deletes the oldest backups beyond maxBackups. Only names this File
// could have given are counted, so nothing else in the directory is touched.
func (w *File) prune() error {
	dir := filepath.Dir(w.path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("prune %s backups: %w", w.path, err)
	}
	prefix, suffix := w.backupPrefixSuffix()
	var backups []string
	for _, e := range entries {
		stamp, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok || e.IsDir() {
			continue
		}
		stamp, ok = strings.CutSuffix(stamp, suffix)
		if !ok {
			continue
		}
		if _, err := time.Parse(backupTimeLayout, stamp); err != nil {
			continue
		}
		backups = append(backups, e.Name())
	}
	if len(backups) <= w.maxBackups {
		return nil
	}
	// The fixed-width timestamp makes name order rotation order.
	slices.Sort(backups)
	var errs []error
	for _, name := range backups[:len(backups)-w.maxBackups] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("prune %s backups: %w", w.path, err)
	}
	return nil
}

var _ io.Writer = (*File)(nil)
