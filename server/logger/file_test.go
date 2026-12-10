package logger

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type testFile struct {
	*File
	dir      string
	reported []error
}

// newTestFile opens dir/server.log with a 10-byte limit and a clock that moves
// a second on every reading, so each rotation gets a name of its own.
func newTestFile(t *testing.T) *testFile {
	t.Helper()
	dir := t.TempDir()
	tf := &testFile{dir: dir}
	f, err := openFile(filepath.Join(dir, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	f.report = func(err error) { tf.reported = append(tf.reported, err) }
	t.Cleanup(func() { f.f.Close() })
	f.maxSize = 10
	clock := time.Date(2026, 12, 10, 6, 37, 0, 0, time.UTC)
	f.now = func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	tf.File = f
	return tf
}

func (tf *testFile) write(t *testing.T, s string) {
	t.Helper()
	if _, err := tf.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func (tf *testFile) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(tf.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// backups lists the rotated files, oldest first.
func (tf *testFile) backups(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(tf.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != "server.log" {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names
}

func TestFileRotatesBeforeAWritePastTheLimit(t *testing.T) {
	tf := newTestFile(t)
	tf.StartRotating()

	tf.write(t, "first\n")
	tf.write(t, "abcd\n") // 11 bytes: past the limit
	tf.write(t, "e\n")

	backups := tf.backups(t)
	if want := []string{"server-20261210T063701.000.log"}; !slices.Equal(backups, want) {
		t.Fatalf("backups = %v, want %v", backups, want)
	}
	if got := tf.read(t, backups[0]); got != "first\n" {
		t.Errorf("backup = %q, want the lines before the rotation", got)
	}
	if got := tf.read(t, "server.log"); got != "abcd\ne\n" {
		t.Errorf("server.log = %q, want the lines since the rotation", got)
	}
	if len(tf.reported) != 0 {
		t.Errorf("reported %v", tf.reported)
	}
}

func TestFileKeepsOnlyTheNewestBackups(t *testing.T) {
	tf := newTestFile(t)
	tf.StartRotating()
	// Not a name the file gives, so not its to delete.
	if err := os.WriteFile(filepath.Join(tf.dir, "server-old.log"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	for i := range defaultMaxBackups + 3 {
		tf.write(t, strings.Repeat(string(rune('a'+i)), 10))
	}

	backups := tf.backups(t)
	if len(backups) != defaultMaxBackups+1 || backups[len(backups)-1] != "server-old.log" {
		t.Fatalf("backups = %v, want %d rotated files and server-old.log", backups, defaultMaxBackups)
	}
	if got := tf.read(t, backups[0]); got != "cccccccccc" {
		t.Errorf("oldest backup kept = %q, want the third file", got)
	}
	if got := tf.read(t, "server.log"); got != "hhhhhhhhhh" {
		t.Errorf("server.log = %q", got)
	}
}

func TestFileKeepsWritingWhenTheRenameFails(t *testing.T) {
	tf := newTestFile(t)
	tf.StartRotating()
	refused := errors.New("in use by another process")
	tf.rename = func(string, string) error { return refused }

	tf.write(t, "first\n")
	tf.write(t, "second\n")
	tf.write(t, "third\n") // within the retry interval: no second attempt

	if got := tf.read(t, "server.log"); got != "first\nsecond\nthird\n" {
		t.Errorf("server.log = %q, want every line", got)
	}
	if len(tf.reported) != 1 || !errors.Is(tf.reported[0], refused) {
		t.Errorf("reported %v, want the refused rename once", tf.reported)
	}

	tf.rename = os.Rename
	tf.retryAt = time.Time{}
	tf.write(t, "fourth\n")

	backups := tf.backups(t)
	if len(backups) != 1 || tf.read(t, backups[0]) != "first\nsecond\nthird\n" {
		t.Errorf("backups = %v, want the retried rotation to hold every earlier line", backups)
	}
	if got := tf.read(t, "server.log"); got != "fourth\n" {
		t.Errorf("server.log = %q", got)
	}
}

// Before the data-directory lock is taken the file only appends, so a server
// refused the lock writes why into server.log and rotates nothing.
func TestFileOnlyAppendsUntilStartRotating(t *testing.T) {
	tf := newTestFile(t)

	tf.write(t, "before the lock\n")
	tf.write(t, "refused\n")

	if got := tf.read(t, "server.log"); got != "before the lock\nrefused\n" {
		t.Errorf("server.log = %q", got)
	}
	if backups := tf.backups(t); len(backups) != 0 {
		t.Fatalf("rotated before StartRotating: %v", backups)
	}

	tf.StartRotating()
	tf.write(t, "locked\n")

	if backups := tf.backups(t); len(backups) != 1 || tf.read(t, backups[0]) != "before the lock\nrefused\n" {
		t.Errorf("backups = %v, want the pre-lock lines rotated intact", backups)
	}
}

// slog's handlers write under a lock of their own, so the failure is found
// while that lock is held; reporting it through the same handler must neither
// wait on it forever nor go missing.
func TestFileReportsAFailedRotationInTheLog(t *testing.T) {
	tf := newTestFile(t)
	tf.StartRotating()
	tf.rename = func(string, string) error { return errors.New("in use by another process") }
	log := slog.New(slog.NewTextHandler(tf.File, nil))
	tf.report = reportThrough(log)

	log.Info("first")
	log.Info("second")

	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(tf.read(t, "server.log"), "log rotation failed") {
		if time.Now().After(deadline) {
			t.Fatalf("server.log never reported the failure:\n%s", tf.read(t, "server.log"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := tf.read(t, "server.log"); !strings.Contains(got, "msg=first") || !strings.Contains(got, "msg=second") {
		t.Errorf("server.log lost a line:\n%s", got)
	}
}
