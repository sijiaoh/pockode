package agent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// SkillsRoot is the directory the session's CLI is given its Skills in, or ""
// for a session that gets none.
//
// It is the session's own and rewritten by every launch (InstallSkills), never
// one directory shared by every session: Claude's --add-dir hands the agent
// write access to it, so whatever an agent changes there reaches no other
// session and does not outlive its process. It goes with the session's
// directory.
//
// A session without Pockode's MCP server gets none — the skills drive that
// server's tools — and nor does a permission reviewer, which is kept from
// everything but its verdict (docs/unattended-mode.md).
func (o StartOptions) SkillsRoot() string {
	if o.Skills == nil || o.DisableMCP || o.PermissionReviewer || o.DataDir == "" || o.SessionID == "" {
		return ""
	}
	return filepath.Join(o.DataDir, "sessions", o.SessionID, "pockode-skills")
}

// InstallSkills makes root hold skills and nothing else, laid out under
// root/skillsDir — the place in the tree the CLI loading them looks. Whatever
// root held before goes: a skill since removed from the server, an older
// version of one, and anything the agent given root wrote into it.
//
// It is not safe to run on one root concurrently; it runs from a launch, and
// process.Manager starts one process at a time.
func InstallSkills(root, skillsDir string, skills fs.FS) error {
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("clear skills directory: %w", err)
	}
	if err := os.CopyFS(filepath.Join(root, skillsDir), skills); err != nil {
		return fmt.Errorf("write skills: %w", err)
	}
	return nil
}
