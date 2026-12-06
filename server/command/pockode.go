package command

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/pockode/server/pockodeskill"
)

// PockodePrefix marks a command name as Pockode's own: /pockode-<name> invokes
// the built-in skill of that name. The whole prefix belongs to Pockode: a
// message invoking a name under it that is not one of the skills is refused
// rather than sent on, so a typo cannot reach the agent as a prompt and a
// user's own command cannot quietly shadow one Pockode adds later.
//
// The web client recognises the prefix too (POCKODE_COMMAND_PREFIX in
// web/src/utils/pockodeCommand.ts); keep the two in sync.
const PockodePrefix = pockodeskill.Prefix

var (
	// ErrUnknownPockodeCommand is a name under PockodePrefix that is not one of
	// Pockode's skills.
	ErrUnknownPockodeCommand = errors.New("unknown Pockode command")
	// ErrNotGitRepo is a skill that needs git, invoked in a project that is not
	// a git repository.
	ErrNotGitRepo = errors.New("not a git repository")
)

// refusal is a CheckPockode error. The client shows its text as it is, so it is
// worded for the user rather than as an error chain, and it still matches its
// sentinel under errors.Is.
type refusal struct {
	kind error
	msg  string
}

func (r *refusal) Error() string { return r.msg }
func (r *refusal) Unwrap() error { return r.kind }

// CheckPockode refuses a message that invokes a Pockode command this project
// cannot run: a name under the prefix that is not one of Pockode's skills, or
// one that needs git outside a repository. Any other message — one that does
// not start with the prefix, or names a skill this project can run — is
// returned nil and sent as typed; the CLI expands the skill itself. Every error
// is the user's to act on, worded to be shown as it is.
func CheckPockode(content string, isGitRepo bool) error {
	rest, ok := strings.CutPrefix(content, "/"+PockodePrefix)
	if !ok {
		return nil
	}
	name := PockodePrefix + rest
	if i := strings.IndexFunc(rest, unicode.IsSpace); i >= 0 {
		name = PockodePrefix + rest[:i]
	}
	if skill, ok := findPockode(name); ok {
		if skill.NeedsGit && !isGitRepo {
			return &refusal{ErrNotGitRepo,
				fmt.Sprintf("/%s needs a git repository. Ask the AI to run `git init`, then send it again.", name)}
		}
		return nil
	}
	// Only what would be accepted here, as command.list offers.
	var names []string
	for _, skill := range pockodeskill.Skills() {
		if offered(skill, isGitRepo) {
			names = append(names, "/"+skill.Name)
		}
	}
	msg := fmt.Sprintf("Unknown Pockode command \"/%s\".", name)
	if len(names) > 0 {
		msg += " Available: " + strings.Join(names, ", ")
	}
	return &refusal{ErrUnknownPockodeCommand, msg}
}

func findPockode(name string) (pockodeskill.Skill, bool) {
	for _, skill := range pockodeskill.Skills() {
		if skill.Name == name {
			return skill, true
		}
	}
	return pockodeskill.Skill{}, false
}

func offered(skill pockodeskill.Skill, isGitRepo bool) bool {
	return isGitRepo || !skill.NeedsGit
}
