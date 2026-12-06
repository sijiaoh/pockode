package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/pockode/server/agent"
)

// testSkills stands in for pockodeskill.FS, which this package does not link.
var testSkills = fstest.MapFS{"pockode-x/SKILL.md": {Data: []byte("x"), Mode: 0o644}}

// skillsSession is a scripted session handed testSkills that keeps
// opts.DisableMCP, which newScriptedSession would otherwise turn on: whether
// the session has Pockode's tools decides whether it gets the skills.
func skillsSession(t *testing.T, opts agent.StartOptions, replies map[string]*rpcResponse) *scriptedSession {
	t.Helper()
	opts.Skills = testSkills
	s := newScriptedSession(t, opts, replies)
	s.sess.opts.DisableMCP = opts.DisableMCP
	return s
}

func TestMountSkills_PointsAppServerAtTheSessionsSkills(t *testing.T) {
	opts := newThreadOpts(t)
	s := skillsSession(t, opts, map[string]*rpcResponse{
		extraRootsMethod: {Result: json.RawMessage(`{}`)},
		"config/read":    {Result: json.RawMessage(`{"config":{}}`)},
		"thread/start":   threadReply("thread-new"),
	})

	if err := s.sess.mountSkills(context.Background()); err != nil {
		t.Fatalf("mountSkills: %v", err)
	}
	if err := s.sess.openThread(context.Background()); err != nil {
		t.Fatalf("openThread: %v", err)
	}

	root := s.sess.opts.SkillsRoot()
	var params struct {
		ExtraRoots []string `json:"extraRoots"`
	}
	if err := json.Unmarshal(s.writer.waitForRequest(t, extraRootsMethod).Params, &params); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(params.ExtraRoots, []string{root}) {
		t.Errorf("extraRoots = %v, want [%s]", params.ExtraRoots, root)
	}
	// Before the thread is opened, so its first turn has them.
	methods := s.methodsSent()
	if i, j := slices.Index(methods, extraRootsMethod), slices.Index(methods, "thread/start"); i < 0 || j < i {
		t.Errorf("requests = %v, want %s before thread/start", methods, extraRootsMethod)
	}
	// Codex reads <root>/<name>/SKILL.md, with no .claude/skills in between.
	if data, err := os.ReadFile(filepath.Join(root, "pockode-x", "SKILL.md")); err != nil || string(data) != "x" {
		t.Errorf("SKILL.md = %q, %v; want the skill's", data, err)
	}
	if events := drainEvents(s.sess.events); len(events) != 0 {
		t.Errorf("events = %v, want none", events)
	}
}

// The method is experimental: a Codex without it still gets a session, and the
// user is told what is missing from it.
func TestMountSkills_RefusedIsAWarningNotAFailure(t *testing.T) {
	s := skillsSession(t, newThreadOpts(t), map[string]*rpcResponse{
		extraRootsMethod: {Error: &rpcError{Code: -32601, Message: "method not found"}},
	})

	if err := s.sess.mountSkills(context.Background()); err != nil {
		t.Fatalf("mountSkills: %v; want the session to start without the skills", err)
	}
	warning, ok := waitForEvent(t, s.sess).(agent.WarningEvent)
	if !ok || warning.Code != "codex_skills_unavailable" {
		t.Errorf("event = %#v, want a codex_skills_unavailable warning", warning)
	}
}

func TestMountSkills_NoneWithoutPockodesTools(t *testing.T) {
	opts := newThreadOpts(t)
	opts.DisableMCP = true
	s := skillsSession(t, opts, map[string]*rpcResponse{})

	if err := s.sess.mountSkills(context.Background()); err != nil {
		t.Fatalf("mountSkills: %v", err)
	}
	if methods := s.methodsSent(); len(methods) != 0 {
		t.Errorf("requests = %v, want none", methods)
	}
	if _, err := os.Stat(filepath.Join(opts.DataDir, "sessions")); !os.IsNotExist(err) {
		t.Errorf("wrote into the data dir (%v); want nothing written", err)
	}
}

func TestSkillMention(t *testing.T) {
	tests := []struct {
		name, text, want string
	}{
		{"bare", "/pockode-x", "$pockode-x"},
		{"args", "/pockode-x API first\nthen UI", "$pockode-x API first\nthen UI"},
		{"not a given skill", "/pockode-y go", "/pockode-y go"},
		{"name run on", "/pockode-xy", "/pockode-xy"},
		{"other slash command", "/review", "/review"},
		{"not at the start", "run /pockode-x", "run /pockode-x"},
		{"a path, not a name", "/pockode-x/SKILL.md", "/pockode-x/SKILL.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skillMention(tt.text, testSkills); got != tt.want {
				t.Errorf("skillMention(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// What Codex reads is $<skill>, and only in a session that was given the
// skills: one without them would be handed a mention of nothing.
func TestSendMessage_InvokesAGivenSkillTheCodexWay(t *testing.T) {
	for _, tt := range []struct {
		name       string
		disableMCP bool
		want       string
	}{
		{"given the skills", false, "$pockode-x go"},
		{"without the skills", true, "/pockode-x go"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()
			writer := &recordingWriteCloser{}
			sess.stdin = writer
			sess.opts = newThreadOpts(t)
			sess.opts.Skills = testSkills
			sess.opts.DisableMCP = tt.disableMCP
			sess.stateMu.Lock()
			sess.threadID = "thread-1"
			sess.stateMu.Unlock()

			if err := sess.SendMessage(agent.Prompt{Text: "/pockode-x go"}); err != nil {
				t.Fatalf("SendMessage: %v", err)
			}
			var params struct {
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			if err := json.Unmarshal(writer.waitForRequest(t, "turn/start").Params, &params); err != nil {
				t.Fatal(err)
			}
			if len(params.Input) != 1 || params.Input[0].Text != tt.want {
				t.Errorf("input = %+v, want the text %q", params.Input, tt.want)
			}
		})
	}
}
