package shell

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestShellEnv(t *testing.T) {
	// The shim directory is a real path joined with the OS separator, so the
	// expectation is too: "/int/zsh" would only hold on a Unix host.
	shim := "ZDOTDIR=" + filepath.Join("/int", "zsh")
	base := []string{"PATH=/bin", "TERM=dumb", "ZDOTDIR=/old", "ZDOTDIR=/mine", "POCKODE_SHELL_NONCE_FD=7", "PWD=/w"}

	got := shellEnv(base, Zsh, "/int")
	want := []string{"PATH=/bin", "PWD=/w", "TERM=xterm-256color", "POCKODE_SHELL_NONCE_FD=3", shim, "POCKODE_USER_ZDOTDIR=/mine"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("zsh: %q", got)
	}

	got = shellEnv([]string{"PATH=/bin"}, Zsh, "/int")
	want = []string{"PATH=/bin", "TERM=xterm-256color", "POCKODE_SHELL_NONCE_FD=3", shim}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("zsh without ZDOTDIR: %q", got)
	}

	got = shellEnv(base, Bash, "/int")
	want = []string{"PATH=/bin", "ZDOTDIR=/old", "ZDOTDIR=/mine", "PWD=/w", "TERM=xterm-256color", "POCKODE_SHELL_NONCE_FD=3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bash: %q", got)
	}
}

func TestValidate(t *testing.T) {
	long := make([]byte, MaxCommandBytes+1)
	for i := range long {
		long[i] = 'a'
	}
	for _, bad := range []string{"", "a\tb", "a\nb", "a\x03", "a\x7f", string(long)} {
		if err := ValidateCommand(bad); err == nil {
			t.Errorf("command %.20q accepted", bad)
		}
	}
	if err := ValidateCommand("a && b; c | d 'é'"); err != nil {
		t.Error(err)
	}
	for _, ok := range []string{"", "a\tb", string(long[:MaxInputBytes])} {
		if err := ValidateInput(ok); err != nil {
			t.Errorf("input %.20q: %v", ok, err)
		}
	}
	for _, bad := range []string{"a\x03", "a\r", string(long[:MaxInputBytes+1])} {
		if err := ValidateInput(bad); err == nil {
			t.Errorf("input %.20q accepted", bad)
		}
	}
}
