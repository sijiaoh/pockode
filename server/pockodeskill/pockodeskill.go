// Package pockodeskill is the source of the pockode-* skills that ship inside
// the server binary, built in memory so a body can be rendered from a template
// that lives beside the rules it has to stay in step with. One SKILL.md serves
// both Claude and Codex; the format and why it is so are in
// docs/pockode-skills.md.
package pockodeskill

import (
	"fmt"
	"io/fs"
	"path"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	"github.com/pockode/server/work"
)

// Prefix starts every built-in skill's name. The names are the same for every
// agent (pockode-lead, not pockode:lead), so one name works wherever the user
// types it.
const Prefix = "pockode-"

// explicitUseOnly opens every built-in skill's description. A skill hands the
// agent a way of working the user chose to ask for, so the agent must not pick
// one up because a conversation happens to mention planning or splitting
// work. It is a request to the model rather than a switch, deliberately: the
// switches (disable-model-invocation, allow_implicit_invocation: false) would
// also stop the skill from loading when the user names it in plain words. It
// comes first so that it is the last thing lost should a CLI shorten a long
// description in the list the model reads.
const explicitUseOnly = "Use only when the user names this skill or explicitly asks for it."

// Skill is one built-in skill.
type Skill struct {
	// Name is the skill's name and the name of its directory.
	Name string
	// Summary says what the skill does. The description the CLI reads is
	// explicitUseOnly followed by this. Keep generic trigger words out of it.
	Summary string
	// Body is the Markdown after the frontmatter.
	Body string
	// NeedsGit marks a skill that means nothing outside a git repository. It is
	// not part of the SKILL.md: Pockode's chat refuses /<name> there before the
	// agent sees it, and the command palette leaves it out.
	NeedsGit bool
}

// Description is what the skill's frontmatter says it is for.
func (s Skill) Description() string {
	return explicitUseOnly + " " + s.Summary
}

// SKILLMarkdown is the skill's SKILL.md.
func (s Skill) SKILLMarkdown() []byte {
	front, err := yaml.Marshal(struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}{s.Name, s.Description()})
	if err != nil {
		// Two strings always marshal.
		panic(fmt.Sprintf("marshal frontmatter of %s: %v", s.Name, err))
	}
	return []byte("---\n" + string(front) + "---\n\n" + s.Body + "\n")
}

// Skills lists every built-in skill.
func Skills() []Skill {
	return []Skill{
		{
			Name:     "pockode-lead",
			Summary:  "Hand this agent the lead of the development agreed in this chat: it drives the work to completion through Pockode stories, merging each one, instead of implementing it itself.",
			Body:     work.BuildPockodeLeadSkill(),
			NeedsGit: true,
		},
	}
}

// FS is every built-in skill laid out as a skills directory: one directory per
// skill, named after it, holding its SKILL.md. process.Manager hands it to
// every session it starts (agent.StartOptions.Skills).
func FS() fs.FS {
	files := fstest.MapFS{}
	for _, s := range Skills() {
		files[path.Join(s.Name, "SKILL.md")] = &fstest.MapFile{Data: s.SKILLMarkdown(), Mode: 0o644}
	}
	return files
}
