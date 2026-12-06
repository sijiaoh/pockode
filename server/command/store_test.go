package command

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pockode/server/pockodeskill"
)

// useAged records a command and rewinds its timestamp, on disk as well as in
// memory, so that a command recorded afterwards is strictly newer. Ordering
// assertions cannot rely on two consecutive time.Now() calls differing: on
// Windows they routinely return the same instant, which leaves List's sort
// nothing to order by and makes the result arbitrary.
func useAged(t *testing.T, store *Store, name string, age time.Duration) {
	t.Helper()
	if _, err := store.Use(name); err != nil {
		t.Fatal(err)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	for i := range store.recent {
		if store.recent[i].Name == name {
			store.recent[i].UsedAt = store.recent[i].UsedAt.Add(-age)
			if err := store.persist(); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("command %q was not recorded", name)
}

func TestList_EmptyStore(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	commands := store.List(true)

	var want []Command
	for _, skill := range pockodeskill.Skills() {
		want = append(want, Command{Name: skill.Name, IsPockode: true, Description: skill.Summary})
	}
	for _, name := range BuiltinCommands {
		want = append(want, Command{Name: name, IsBuiltin: true})
	}
	if !slices.Equal(commands, want) {
		t.Errorf("List() = %+v, want %+v", commands, want)
	}
}

// A Pockode command the user has used sorts by recency like any other, and
// keeps its kind and description there.
func TestList_UsedPockodeCommandSortsByRecency(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	useAged(t, store, "help", time.Hour)
	store.Use("pockode-lead")

	commands := store.List(true)

	if commands[0].Name != "pockode-lead" || !commands[0].IsPockode || commands[0].Description == "" {
		t.Errorf("first = %+v, want pockode-lead as a described Pockode command", commands[0])
	}
	count := 0
	for _, cmd := range commands {
		if cmd.Name == "pockode-lead" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("pockode-lead listed %d times, want once", count)
	}
}

// The prefix is Pockode's, so a name under it that is not a Pockode command —
// one sent before the prefix was reserved, or a command since removed — would
// only be offered to be refused.
func TestList_OmitsUnknownPockodeNamesFromHistory(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	store.Use("pockode-gone")

	for _, cmd := range store.List(true) {
		if cmd.Name == "pockode-gone" {
			t.Errorf("List() offers %+v", cmd)
		}
	}
}

// A command that needs git would only be offered to be refused in a project
// without a repository, even one the user has sent before.
func TestList_OmitsGitCommandsOutsideARepository(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	store.Use("pockode-lead")

	for _, cmd := range store.List(false) {
		if cmd.Name == "pockode-lead" {
			t.Errorf("List(false) offers %+v", cmd)
		}
	}
	if first := store.List(true)[0]; first.Name != "pockode-lead" {
		t.Errorf("List(true)[0] = %q, want the recently used pockode-lead", first.Name)
	}
}

func TestList_RecentCommandsFirst(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	useAged(t, store, "help", time.Hour)
	store.Use("model")

	commands := store.List(true)

	if commands[0].Name != "model" {
		t.Errorf("expected 'model' first, got %s", commands[0].Name)
	}
	if commands[1].Name != "help" {
		t.Errorf("expected 'help' second, got %s", commands[1].Name)
	}
}

func TestList_CustomCommandMarkedAsNotBuiltin(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	store.Use("my-custom-cmd")

	commands := store.List(true)

	if commands[0].Name != "my-custom-cmd" {
		t.Errorf("expected 'my-custom-cmd' first, got %s", commands[0].Name)
	}
	if commands[0].IsBuiltin {
		t.Error("expected custom command to not be builtin")
	}
}

func TestList_DuplicateUsageDeduped(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	useAged(t, store, "help", 2*time.Hour)
	useAged(t, store, "model", time.Hour)
	store.Use("help")

	commands := store.List(true)

	if commands[0].Name != "help" {
		t.Errorf("expected 'help' first (most recent), got %s", commands[0].Name)
	}
	if commands[1].Name != "model" {
		t.Errorf("expected 'model' second, got %s", commands[1].Name)
	}

	helpCount := 0
	for _, cmd := range commands {
		if cmd.Name == "help" {
			helpCount++
		}
	}
	if helpCount != 1 {
		t.Errorf("expected 1 'help' entry, got %d", helpCount)
	}
}

func TestUse_TrimsOldEntries(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "commands.json")

	// Create initial data at max limit (all in the past)
	var initial []RecentCommand
	baseTime := time.Now().Add(-time.Hour)
	for i := 0; i < maxRecentCommands; i++ {
		initial = append(initial, RecentCommand{
			Name:   fmt.Sprintf("cmd%d", i),
			UsedAt: baseTime.Add(time.Duration(i) * time.Second),
		})
	}
	data, _ := json.Marshal(initial)
	os.WriteFile(filePath, data, 0644)

	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Adding one more triggers trim
	store.Use("final")

	commands := store.List(true)
	if len(commands) > maxRecentCommands+len(pockodeskill.Skills())+len(BuiltinCommands) {
		t.Errorf("expected at most %d commands, got %d", maxRecentCommands+len(pockodeskill.Skills())+len(BuiltinCommands), len(commands))
	}

	// Verify newest entry is kept
	if commands[0].Name != "final" {
		t.Errorf("expected 'final' first (newest), got %s", commands[0].Name)
	}

	// Verify oldest entries are removed
	for _, cmd := range commands {
		if cmd.Name == "cmd0" {
			t.Error("expected 'cmd0' (oldest) to be removed")
		}
	}
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	useAged(t, store, "help", time.Hour)
	store.Use("model")

	store2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	commands := store2.List(true)
	if commands[0].Name != "model" {
		t.Errorf("expected 'model' first after reload, got %s", commands[0].Name)
	}
}

func TestNewStore_DeduplicatesOnLoad(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "commands.json")

	duplicateData := `[
		{"name": "help", "usedAt": "2024-01-01T00:00:00Z"},
		{"name": "model", "usedAt": "2024-01-02T00:00:00Z"},
		{"name": "help", "usedAt": "2024-01-03T00:00:00Z"}
	]`
	os.WriteFile(filePath, []byte(duplicateData), 0644)

	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	commands := store.List(true)

	helpCount := 0
	for _, cmd := range commands {
		if cmd.Name == "help" {
			helpCount++
		}
	}
	if helpCount != 1 {
		t.Errorf("expected 1 'help' entry, got %d", helpCount)
	}

	if commands[0].Name != "help" {
		t.Errorf("expected 'help' first (most recent), got %s", commands[0].Name)
	}
}

// A commands.json truncated by a crash must not block server startup: NewStore
// quarantines it and starts from empty.
func TestNewStore_CorruptFileIsQuarantined(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "commands.json")
	os.WriteFile(filePath, []byte(`[{"name": "help", "used`), 0644)

	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore on corrupt file: %v", err)
	}

	for _, cmd := range store.List(true) {
		if !cmd.IsBuiltin && !cmd.IsPockode {
			t.Errorf("expected no history after corruption, got %s", cmd.Name)
		}
	}

	if _, err := os.Stat(filePath + ".corrupt"); err != nil {
		t.Errorf("corrupt file was not quarantined: %v", err)
	}

	// The store must still be usable afterwards.
	if _, err := store.Use("model"); err != nil {
		t.Fatalf("Use after recovery: %v", err)
	}
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.List(true)[0].Name != "model" {
		t.Errorf("expected 'model' first after recovery, got %s", reloaded.List(true)[0].Name)
	}
}

func TestIsValidName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		isValid bool
	}{
		// Valid commands
		{"simple", "help", true},
		{"with-hyphen", "my-command", true},
		{"with-numbers", "cmd123", true},
		{"namespaced", "plugin:command", true},
		{"namespaced-with-hyphen", "my-plugin:my-command", true},

		// Valid - underscores (e.g., pr_comments)
		{"underscore", "my_command", true},
		{"underscore-builtin", "pr_comments", true},

		// Invalid - file paths
		{"file-path", "path/to/file", false},
		{"absolute-path", "Users/name/file", false},

		// Invalid - dotfiles
		{"dotfile", ".env", false},
		{"dotfile-path", ".config/file", false},

		// Invalid - uppercase
		{"uppercase", "Help", false},
		{"mixed-case", "myCommand", false},

		// Invalid - special chars
		{"starts-with-number", "123cmd", false},
		{"starts-with-hyphen", "-cmd", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsValidName(tt.input)
			if got != tt.isValid {
				t.Errorf("IsValidName(%q) = %v, want %v", tt.input, got, tt.isValid)
			}
		})
	}
}

func TestUse_InvalidName(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		input string
	}{
		{"file-path", "path/to/file"},
		{"dotfile", ".env"},
		{"uppercase", "Help"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorded, err := store.Use(tt.input)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if recorded {
				t.Errorf("expected Use(%q) to return false, got true", tt.input)
			}
		})
	}

	// Verify nothing was recorded
	commands := store.List(true)
	for _, cmd := range commands {
		if !cmd.IsBuiltin && !cmd.IsPockode {
			t.Errorf("unexpected custom command recorded: %s", cmd.Name)
		}
	}
}
