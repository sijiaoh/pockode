package filetransfer

import (
	"os/exec"
	"strings"
	"testing"
)

// commitFile commits one file to a fresh repository in the handler's work
// directory and returns the commit's hash.
func commitFile(t *testing.T, workDir, name string, data []byte) string {
	t.Helper()
	writeFile(t, workDir, name, data)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@test.com"}, args...)...)
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init")
	git("add", ".")
	git("commit", "--no-gpg-sign", "-m", "initial")
	return git("rev-parse", "HEAD")
}
