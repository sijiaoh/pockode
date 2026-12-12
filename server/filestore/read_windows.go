//go:build windows

package filestore

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isOpenSharingViolation reports whether a failed open looks like a rename
// holding the file. Unlike isRetryableRenameError it leaves ACCESS_DENIED out:
// an open that a rename blocks is refused as a sharing violation, so a denied
// open is a real one.
func isOpenSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
