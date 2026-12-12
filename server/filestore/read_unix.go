//go:build !windows

package filestore

// isOpenSharingViolation reports whether a failed open is worth retrying.
// rename(2) never makes the file it replaces unopenable, so it never is.
func isOpenSharingViolation(error) bool {
	return false
}
