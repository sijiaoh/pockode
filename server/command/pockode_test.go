package command

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckPockode(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		isGitRepo bool
		want      error
	}{
		{"known skill", "/pockode-lead", true, nil},
		{"known skill with args", "/pockode-lead  start with the API\nthen the UI", true, nil},
		{"unknown name", "/pockode-nope x", true, ErrUnknownPockodeCommand},
		{"prefix alone", "/pockode-", true, ErrUnknownPockodeCommand},
		// Only the name up to the first whitespace is the command's.
		{"known name run on", "/pockode-leadx", true, ErrUnknownPockodeCommand},
		{"needs git outside a repository", "/pockode-lead", false, ErrNotGitRepo},
		// Not Pockode's: sent as typed.
		{"other slash command", "/review", false, nil},
		{"no dash", "/pockode", false, nil},
		{"not at the start", "please run /pockode-nope", false, nil},
		{"plain text", "hello", false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPockode(tt.content, tt.isGitRepo)
			if tt.want == nil {
				if err != nil {
					t.Errorf("CheckPockode(%q) = %v, want nil", tt.content, err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Errorf("CheckPockode(%q) = %v, want %v", tt.content, err, tt.want)
			}
		})
	}
}

func TestCheckPockode_UnknownNamesTheAvailableCommands(t *testing.T) {
	err := CheckPockode("/pockode-nope", true)
	for _, want := range []string{`"/pockode-nope"`, "Available: /pockode-lead"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to name %s", err, want)
		}
	}
}

// Offering a command the next message would refuse is a dead end.
func TestCheckPockode_UnknownLeavesOutCommandsThatNeedGit(t *testing.T) {
	err := CheckPockode("/pockode-nope", false)
	if !errors.Is(err, ErrUnknownPockodeCommand) {
		t.Fatalf("err = %v, want ErrUnknownPockodeCommand", err)
	}
	if strings.Contains(err.Error(), "/pockode-lead") || strings.Contains(err.Error(), "Available") {
		t.Errorf("err = %q, want it not to offer /pockode-lead outside a repository", err)
	}
}
