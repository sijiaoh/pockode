package agent

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

// testSkills stands in for pockodeskill.FS, which this package does not link.
var testSkills = fstest.MapFS{
	"pockode-a/SKILL.md": {Data: []byte("a"), Mode: 0o644},
	"pockode-b/SKILL.md": {Data: []byte("b"), Mode: 0o644},
}

// InstallSkills leaves root holding the skills and nothing else, however many
// times it runs and whatever was there before.
func TestInstallSkills_RootHoldsExactlyTheSkills(t *testing.T) {
	for _, skillsDir := range []string{".", filepath.Join(".claude", "skills")} {
		t.Run(skillsDir, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "skills")

			// What a previous server version or the agent left behind: a skill
			// that no longer ships, an edited SKILL.md, stray files.
			for name, data := range map[string]string{
				filepath.Join(skillsDir, "pockode-gone", "SKILL.md"): "removed skill",
				filepath.Join(skillsDir, "pockode-a", "SKILL.md"):    "edited by the agent",
				filepath.Join(skillsDir, "pockode-a", "notes.md"):    "written by the agent",
				"CLAUDE.md": "planted",
			} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			for range 2 {
				if err := InstallSkills(root, skillsDir, testSkills); err != nil {
					t.Fatalf("InstallSkills: %v", err)
				}
			}

			got := map[string]string{}
			err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				data, err := os.ReadFile(path)
				got[filepath.ToSlash(rel)] = string(data)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{}
			for name, f := range testSkills {
				want[filepath.ToSlash(filepath.Join(skillsDir, name))] = string(f.Data)
			}
			if len(got) != len(want) {
				t.Fatalf("files under root = %v, want %v", got, want)
			}
			for name, data := range want {
				if got[name] != data {
					t.Errorf("%s = %q, want %q", name, got[name], data)
				}
			}
		})
	}
}

func TestSkillsRoot(t *testing.T) {
	opts := StartOptions{DataDir: "/data", SessionID: "s1", Skills: testSkills}
	if got, want := opts.SkillsRoot(), filepath.Join("/data", "sessions", "s1", "pockode-skills"); got != want {
		t.Errorf("SkillsRoot = %q, want %q", got, want)
	}

	none := map[string]StartOptions{
		"no skills handed in": {DataDir: "/data", SessionID: "s1"},
		"permission reviewer": {DataDir: "/data", SessionID: "r1", Skills: testSkills, PermissionReviewer: true},
		"without MCP":         {DataDir: "/data", SessionID: "s1", Skills: testSkills, DisableMCP: true},
		"no session":          {DataDir: "/data", Skills: testSkills},
	}
	for name, opts := range none {
		if got := opts.SkillsRoot(); got != "" {
			t.Errorf("%s: SkillsRoot = %q, want none", name, got)
		}
	}
}
