package filestore

import (
	"os"
	"time"
)

// A lock-free reader of a file that is replaced by rename (WriteFileAtomic,
// Rename) can arrive while the rename is under way. On Windows the rename holds
// the file open for deletion, and opening it then fails with a sharing
// violation instead of landing on either version — the reader-side twin of
// the contention Rename retries. The rename is over in well under a
// millisecond, so the same budget as Rename's is plenty.
//
// On unix isOpenSharingViolation always reports false, so the loops collapse to
// a single call.
const (
	openAttempts   = renameAttempts
	openRetryDelay = renameRetryDelay
)

// Open is os.Open for a file another writer may rename over while it is being
// opened, for a caller that reads without the lock: it retries while Windows
// reports the file held by that rename.
//
// A caller that holds the lock (ReadFileLocked) does not need it — no writer
// of ours renames while a reader holds the shared lock.
func Open(path string) (*os.File, error) {
	for attempt := 1; ; attempt++ {
		f, err := os.Open(path)
		if err == nil || attempt == openAttempts || !isOpenSharingViolation(err) {
			return f, err
		}
		time.Sleep(openRetryDelay)
	}
}

// ReadFile is os.ReadFile for a file another writer may rename over, read
// without the lock; see Open.
func ReadFile(path string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		data, err := os.ReadFile(path)
		if err == nil || attempt == openAttempts || !isOpenSharingViolation(err) {
			return data, err
		}
		time.Sleep(openRetryDelay)
	}
}
