//go:build windows

package filestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A file held without read sharing is what a rename in progress looks like to
// an opener. ReadFile waits it out; os.ReadFile, the control, does not.
func TestReadFile_WaitsOutASharingViolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte("contents"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold file: %v", err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		windows.CloseHandle(h)
		t.Fatalf("os.ReadFile of a held file = %v, want a sharing violation", err)
	}
	time.AfterFunc(3*openRetryDelay, func() { windows.CloseHandle(h) })

	data, err := ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(data) != "contents" {
		t.Errorf("ReadFile = %q, want %q", data, "contents")
	}
}

func TestIsOpenSharingViolation(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"sharing violation", windows.ERROR_SHARING_VIOLATION, true},
		{"access denied", windows.ERROR_ACCESS_DENIED, false},
		{"file not found", windows.ERROR_FILE_NOT_FOUND, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wrapped := &os.PathError{Op: "open", Path: "a.json", Err: tt.err}
			if got := isOpenSharingViolation(wrapped); got != tt.want {
				t.Errorf("isOpenSharingViolation(%v) = %v, want %v", wrapped, got, tt.want)
			}
		})
	}
}
