package codex

import (
	"context"
	"fmt"

	"github.com/pockode/server/agent"
)

// extraRootsMethod adds directories app-server looks for skills in, on top of
// the ones it finds itself. Codex has no config key that adds one (0.172.0:
// skills.config only switches skills it has already found), and what this sets
// lives in the app-server process alone — nothing is written to CODEX_HOME,
// which is the user's own ~/.codex for the default profile. So every
// app-server Pockode starts is told again.
//
// Measured on codex-cli 0.172.0, with the skills laid out as
// <root>/<name>/SKILL.md: a skill under the root is listed by its own name
// (pockode-lead) and invoked by $pockode-lead or by name in plain words, on a
// thread started, resumed or forked after the call, and on one started before
// it. It is an experimental method, which initializeParams already declares.
const extraRootsMethod = "skills/extraRoots/set"

// mountSkills installs the built-in pockode-* skills for this process and
// points app-server at them. Called between the handshake and opening the
// thread, so that the first turn already has them.
//
// Failing to write them fails the start, like any other file Pockode writes
// for a launch. Codex refusing the method does not: the session works without
// the skills, and the user is told it does, since an experimental method may be
// gone from the Codex they update to.
func (s *appSession) mountSkills(ctx context.Context) error {
	root := s.opts.SkillsRoot()
	if root == "" {
		return nil
	}
	if err := agent.InstallSkills(root, ".", s.opts.Skills); err != nil {
		return fmt.Errorf("install pockode skills: %w", err)
	}
	_, err := s.sendRPC(ctx, extraRootsMethod, map[string]interface{}{"extraRoots": []string{root}})
	if err == nil {
		return nil
	}
	// Out of budget or the process is gone: opening the thread is about to fail
	// for the same reason, and that is the error worth reporting.
	if ctx.Err() != nil {
		return err
	}
	s.log.Warn("codex refused the pockode skills", "method", extraRootsMethod, "error", err)
	s.emitEvent(agent.WarningEvent{
		Message: fmt.Sprintf("Codex would not load Pockode's skills (%s), so this session runs without them: $pockode-lead and the other pockode-* skills are unavailable.", err),
		Code:    "codex_skills_unavailable",
	})
	return nil
}
