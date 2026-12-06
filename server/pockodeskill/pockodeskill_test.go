package pockodeskill

import (
	"bytes"
	"io/fs"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"
)

// validName is the name both CLIs accept: Claude's rule (lowercase letters,
// digits and hyphens, at most 64 characters) is the stricter of the two.
var validName = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// maxDescription is Claude's and Codex's limit on a skill's description.
const maxDescription = 1024

func TestSkills_FrontmatterBothCLIsRead(t *testing.T) {
	for _, s := range Skills() {
		t.Run(s.Name, func(t *testing.T) {
			md := s.SKILLMarkdown()
			rest, ok := bytes.CutPrefix(md, []byte("---\n"))
			if !ok {
				t.Fatalf("SKILL.md does not open with frontmatter:\n%s", md)
			}
			front, body, ok := bytes.Cut(rest, []byte("\n---\n"))
			if !ok {
				t.Fatalf("frontmatter is not closed:\n%s", md)
			}
			var fields map[string]any
			if err := yaml.Unmarshal(front, &fields); err != nil {
				t.Fatalf("frontmatter is not YAML: %v\n%s", err, front)
			}
			if len(fields) != 2 {
				t.Errorf("frontmatter fields = %v, want only name and description", fields)
			}
			if fields["name"] != s.Name {
				t.Errorf("name = %v, want %q", fields["name"], s.Name)
			}
			if !strings.HasPrefix(s.Name, Prefix) || !validName.MatchString(s.Name) {
				t.Errorf("name %q must start with %q and be lowercase letters, digits and hyphens, at most 64", s.Name, Prefix)
			}
			desc, _ := fields["description"].(string)
			if desc != s.Description() {
				t.Errorf("description = %q, want %q", desc, s.Description())
			}
			// Claude rejects angle brackets in a description; a line break
			// would be the first thing a lax frontmatter reader gets wrong.
			if len(desc) > maxDescription || strings.ContainsAny(desc, "<>\n") {
				t.Errorf("description must be one line of at most %d characters without angle brackets: %q", maxDescription, desc)
			}
			if strings.TrimSpace(string(body)) != strings.TrimSpace(s.Body) {
				t.Errorf("body after the frontmatter differs from Body")
			}
		})
	}
}

func TestSkills_ShareTheExplicitUseSentence(t *testing.T) {
	for _, s := range Skills() {
		// First, where a CLI that shortens a long description cannot cut it.
		if !strings.HasPrefix(s.Description(), explicitUseOnly+" ") {
			t.Errorf("%s: description %q does not open with the shared explicit-use sentence", s.Name, s.Description())
		}
		if strings.Contains(s.Summary, explicitUseOnly) {
			t.Errorf("%s: Summary repeats the explicit-use sentence; it is added once by Description", s.Name)
		}
	}
}

func TestSkills_BodyNeverUsesArgumentPlaceholders(t *testing.T) {
	for _, s := range Skills() {
		if strings.Contains(s.Body, "$ARGUMENTS") || strings.Contains(s.Body, "{{") {
			t.Errorf("%s: body holds a placeholder one of the CLIs would leave literal:\n%s", s.Name, s.Body)
		}
	}
}

func TestFS_OneDirectoryPerSkill(t *testing.T) {
	var want []string
	for _, s := range Skills() {
		want = append(want, s.Name+"/SKILL.md")
	}
	if err := fstest.TestFS(FS(), want...); err != nil {
		t.Fatal(err)
	}
	for _, s := range Skills() {
		got, err := fs.ReadFile(FS(), s.Name+"/SKILL.md")
		if err != nil || !bytes.Equal(got, s.SKILLMarkdown()) {
			t.Errorf("%s/SKILL.md = %q, %v; want the skill's SKILL.md", s.Name, got, err)
		}
	}
}
