package filestore

import (
	"path/filepath"
	"testing"
)

// A reader that takes no lock must still never fail on a file being replaced
// under it: it lands on the old version or the new one. On Windows each rename
// briefly makes the file unopenable, so without the retry this read fails with
// a sharing violation (the session index read that failed in CI).
func TestReadFile_NeverFailsWhileTheFileIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	if err := WriteFileAtomic(path, []byte("old"), 0644); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	// The writer keeps going past a failed write: a reader opening the file
	// in a tight loop can outlast Rename's own retries on Windows, which is
	// the writer's side of the race and not what this pins. It only has to
	// have replaced the file at all, or nothing raced.
	done := make(chan struct{})
	replaced := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-done:
				replaced <- n
				return
			default:
			}
			if WriteFileAtomic(path, []byte("new"), 0644) == nil {
				n++
			}
		}
	}()

	for range 2000 {
		data, err := ReadFile(path)
		if err != nil {
			t.Errorf("ReadFile failed during a replace: %v", err)
			break
		}
		if s := string(data); s != "old" && s != "new" {
			t.Errorf("ReadFile = %q, want a whole version", s)
			break
		}
		f, err := Open(path)
		if err != nil {
			t.Errorf("Open failed during a replace: %v", err)
			break
		}
		f.Close()
	}
	close(done)
	if n := <-replaced; n == 0 {
		t.Fatal("the file was never replaced while it was read")
	}
}
