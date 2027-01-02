package worktree

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/chat"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/watch"
	"github.com/pockode/server/work"
)

// idleAgent starts sessions that produce nothing, so the kickoff message has
// somewhere to go without a CLI being installed.
type idleAgent struct{}

func (idleAgent) Start(context.Context, agent.StartOptions) (agent.Session, error) {
	return &idleSession{events: make(chan agent.AgentEvent)}, nil
}

type idleSession struct{ events chan agent.AgentEvent }

func (s *idleSession) Events() <-chan agent.AgentEvent { return s.events }
func (s *idleSession) SendMessage(agent.Prompt) error  { return nil }
func (s *idleSession) SendPermissionResponse(agent.PermissionRequestData, agent.PermissionChoice) error {
	return nil
}
func (s *idleSession) DenyPermissionWithMessage(agent.PermissionRequestData, string) error {
	return nil
}
func (s *idleSession) SendInterrupt() error { return nil }
func (s *idleSession) Close()               { close(s.events) }

type starterEnv struct {
	roles        agentrole.Store
	sessionStore session.Store
	works        work.Store
	ops          *work.Operations
}

// start creates a story for a role and starts it as the server does.
func (e starterEnv) start(t *testing.T, roleID string) (work.Work, error) {
	t.Helper()
	w, err := e.works.Create(context.Background(), work.Work{Title: "do a thing", Body: "the first brief", AgentRoleID: roleID})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	return e.ops.StartWork(context.Background(), w.ID, nil)
}

func (e starterEnv) sessionCount(t *testing.T) int {
	t.Helper()
	sessions, err := e.sessionStore.List()
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	return len(sessions)
}

// newStarterEnv wires a WorkStarter onto a real session store in the main
// worktree, with the worktree pre-registered so Manager.Get hands it back
// without touching git. Roles in seed are written to disk before the role store
// opens, which is the only way to plant an engine the store's own validation
// would now reject — see TestWorkStarter_RejectsEngineTheAgentCannotRun.
func newStarterEnv(t *testing.T, defaults settings.Settings, seed ...agentrole.AgentRole) starterEnv {
	t.Helper()

	dataDir := t.TempDir()
	sessionStore, err := session.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}

	agents := agent.NewRegistry()
	agents.Register(session.AgentTypeClaude, idleAgent{})
	agents.Register(session.AgentTypeCodex, idleAgent{})
	pm := process.NewManager(agents, "", t.TempDir(), dataDir, "", sessionStore, projection.FromReader(sessionStore), session.LeaseBudgets{Idle: time.Minute})
	t.Cleanup(pm.Shutdown)

	wt := &Worktree{
		WorkDir:        t.TempDir(),
		SessionStore:   sessionStore,
		ProcessManager: pm,
		ChatClient:     chat.NewClient(sessionStore, projection.FromReader(sessionStore), pm),
		subscribers:    make(map[watch.Notifier]struct{}),
	}

	wm := &Manager{
		registry:  NewRegistry(t.TempDir(), dataDir),
		agents:    agents,
		dataDir:   dataDir,
		worktrees: map[string]*Worktree{"": wt},
	}

	roleDir := t.TempDir()
	if len(seed) > 0 {
		writeRoleIndex(t, roleDir, seed)
	}
	roleStore, err := agentrole.NewFileStore(roleDir)
	if err != nil {
		t.Fatalf("agentrole.NewFileStore: %v", err)
	}

	settingsStore, err := settings.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	if err := settingsStore.Update(defaults); err != nil {
		t.Fatalf("settings Update: %v", err)
	}

	works, err := work.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("work.NewFileStore: %v", err)
	}
	starter := NewWorkStarter(wm, roleStore, settingsStore)

	return starterEnv{
		works:        works,
		ops:          work.NewOperations(works, starter, nil, nil),
		roles:        roleStore,
		sessionStore: sessionStore,
	}
}

func writeRoleIndex(t *testing.T, dataDir string, roles []agentrole.AgentRole) {
	t.Helper()
	dir := filepath.Join(dataDir, "agent-roles")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir agent-roles: %v", err)
	}
	data, err := json.Marshal(map[string]any{"roles": roles})
	if err != nil {
		t.Fatalf("marshal roles: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), data, 0644); err != nil {
		t.Fatalf("write role index: %v", err)
	}
}

func newRole(t *testing.T, store agentrole.Store, r agentrole.AgentRole) agentrole.AgentRole {
	t.Helper()
	created, err := store.Create(context.Background(), r)
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	return created
}

// TestWorkStarter_SessionEngineComesFromRole pins down which of the two sources
// of an engine wins: the role names one, and the global defaults only fill in
// what the role left open.
func TestWorkStarter_SessionEngineComesFromRole(t *testing.T) {
	tests := []struct {
		name     string
		defaults settings.Settings
		role     agentrole.AgentRole
		want     session.SessionMeta
	}{
		{
			name:     "role names the whole engine",
			defaults: settings.Settings{DefaultAgentType: session.AgentTypeClaude, DefaultMode: session.ModeYolo},
			role:     agentrole.AgentRole{Name: "reviewer", AgentType: session.AgentTypeCodex, Model: "gpt-5.6-sol", Effort: "high"},
			want:     session.SessionMeta{AgentType: session.AgentTypeCodex, Mode: session.ModeYolo, Model: "gpt-5.6-sol", Effort: "high"},
		},
		{
			name:     "role leaves the agent open",
			defaults: settings.Settings{DefaultAgentType: session.AgentTypeCodex, DefaultMode: session.ModeDefault},
			role:     agentrole.AgentRole{Name: "engineer"},
			want:     session.SessionMeta{AgentType: session.AgentTypeCodex, Mode: session.ModeDefault},
		},
		{
			name: "role leaving the engine open takes the global model and effort",
			defaults: settings.Settings{
				DefaultAgentType: session.AgentTypeClaude,
				DefaultModel:     "opus",
				DefaultEffort:    "high",
				DefaultMode:      session.ModeDefault,
			},
			role: agentrole.AgentRole{Name: "engineer"},
			want: session.SessionMeta{AgentType: session.AgentTypeClaude, Mode: session.ModeDefault, Model: "opus", Effort: "high"},
		},
		{
			name: "role on the same agent as the global default takes its model",
			defaults: settings.Settings{
				DefaultAgentType: session.AgentTypeClaude,
				DefaultModel:     "opus",
				DefaultMode:      session.ModeDefault,
			},
			role: agentrole.AgentRole{Name: "engineer", AgentType: session.AgentTypeClaude, Effort: "low"},
			want: session.SessionMeta{AgentType: session.AgentTypeClaude, Mode: session.ModeDefault, Model: "opus", Effort: "low"},
		},
		{
			name: "role on another agent is not given the global model",
			defaults: settings.Settings{
				DefaultAgentType: session.AgentTypeClaude,
				DefaultModel:     "opus",
				DefaultEffort:    "high",
				DefaultMode:      session.ModeDefault,
			},
			role: agentrole.AgentRole{Name: "reviewer", AgentType: session.AgentTypeCodex},
			want: session.SessionMeta{AgentType: session.AgentTypeCodex, Mode: session.ModeDefault},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newStarterEnv(t, tt.defaults)
			role := newRole(t, env.roles, tt.role)

			w, err := env.start(t, role.ID)
			if err != nil {
				t.Fatalf("start: %v", err)
			}

			got, found, err := env.sessionStore.Get(w.SessionID)
			if err != nil || !found {
				t.Fatalf("Get session: found=%v err=%v", found, err)
			}
			if got.AgentType != tt.want.AgentType || got.Mode != tt.want.Mode ||
				got.Model != tt.want.Model || got.Effort != tt.want.Effort {
				t.Errorf("engine = %q/%q/%q/%q, want %q/%q/%q/%q",
					got.AgentType, got.Mode, got.Model, got.Effort,
					tt.want.AgentType, tt.want.Mode, tt.want.Model, tt.want.Effort)
			}
		})
	}
}

// A global default the server no longer offers breaks work start just as a
// stale role does, and the error has to send the user to the settings rather
// than to the role, which holds no model at all.
func TestWorkStarter_RejectsStaleGlobalEngine(t *testing.T) {
	role := agentrole.AgentRole{ID: "role-1", Name: "engineer"}
	defaults := settings.Settings{
		DefaultAgentType: session.AgentTypeClaude,
		DefaultModel:     "retired-model",
		DefaultMode:      session.ModeDefault,
	}
	env := newStarterEnv(t, defaults, role)

	_, err := env.start(t, role.ID)
	if err == nil {
		t.Fatal("expected an error for a global model the agent cannot run")
	}
	if !strings.Contains(err.Error(), "global defaults") {
		t.Errorf("error %q does not point at the settings the value lives in", err)
	}
	if env.sessionCount(t) != 0 {
		t.Error("a session was created despite the invalid engine")
	}
}

// TestWorkStarter_RestartKeepsSessionEngine covers the restart path: the session
// already exists, so it owns its engine, and a role edited in the meantime must
// not be written back over it.
func TestWorkStarter_RestartKeepsSessionEngine(t *testing.T) {
	defaults := settings.Settings{DefaultAgentType: session.AgentTypeClaude, DefaultMode: session.ModeDefault}
	env := newStarterEnv(t, defaults)
	role := newRole(t, env.roles, agentrole.AgentRole{Name: "engineer", AgentType: session.AgentTypeClaude, Model: "opus", Effort: "high"})

	w, err := env.start(t, role.ID)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}

	codex := session.AgentTypeCodex
	if err := env.roles.Update(context.Background(), role.ID, agentrole.UpdateFields{AgentType: &codex}); err != nil {
		t.Fatalf("switch role agent: %v", err)
	}

	if err := env.ops.StopWork(context.Background(), w.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := env.ops.StartWork(context.Background(), w.ID, nil); err != nil {
		t.Fatalf("restart: %v", err)
	}

	got, _, err := env.sessionStore.Get(w.SessionID)
	if err != nil {
		t.Fatalf("Get session: %v", err)
	}
	if got.AgentType != session.AgentTypeClaude || got.Model != "opus" || got.Effort != "high" {
		t.Errorf("restart rewrote the engine to %q/%q/%q", got.AgentType, got.Model, got.Effort)
	}
}

// TestWorkStarter_RejectsEngineTheAgentCannotRun covers a role carrying a model
// the server no longer offers — what an upgrade that retires a model leaves
// behind. Starting must fail loudly, naming the role that has to be fixed.
func TestWorkStarter_RejectsEngineTheAgentCannotRun(t *testing.T) {
	stale := agentrole.AgentRole{
		ID:        "role-1",
		Name:      "engineer",
		AgentType: session.AgentTypeClaude,
		Model:     "retired-model",
	}
	defaults := settings.Settings{DefaultAgentType: session.AgentTypeClaude, DefaultMode: session.ModeDefault}
	env := newStarterEnv(t, defaults, stale)

	_, err := env.start(t, stale.ID)
	if err == nil {
		t.Fatal("expected an error for a model the agent cannot run")
	}
	if !strings.Contains(err.Error(), stale.Name) || !strings.Contains(err.Error(), stale.ID) {
		t.Errorf("error %q does not name the role to fix", err)
	}
	if env.sessionCount(t) != 0 {
		t.Error("a session was created despite the invalid engine")
	}
}

// A role, its steps and a description edited while the work was stopped are what its
// restart carries.
func TestWorkStarter_RestartCarriesTheCurrentRoleAndDescription(t *testing.T) {
	ctx := context.Background()
	env := newStarterEnv(t, settings.Settings{DefaultAgentType: session.AgentTypeClaude, DefaultMode: session.ModeDefault})
	role := newRole(t, env.roles, agentrole.AgentRole{Name: "engineer", RolePrompt: "the first instructions", Steps: []string{"build it", "check it"}})

	w, err := env.start(t, role.ID)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	if _, err := env.works.StepDone(ctx, w.ID, 2); err != nil {
		t.Fatalf("step done: %v", err)
	}
	if err := env.ops.StopWork(ctx, w.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	instructions, brief := "the second instructions", "the second brief"
	steps := []string{"build it", "check it twice", "write it up"}
	if err := env.roles.Update(ctx, role.ID, agentrole.UpdateFields{RolePrompt: &instructions, Steps: &steps}); err != nil {
		t.Fatalf("edit role: %v", err)
	}
	if err := env.works.Update(ctx, w.ID, work.UpdateFields{Body: &brief}, false); err != nil {
		t.Fatalf("edit work: %v", err)
	}
	if _, err := env.ops.StartWork(ctx, w.ID, nil); err != nil {
		t.Fatalf("restart: %v", err)
	}

	records, err := env.sessionStore.GetHistory(ctx, w.SessionID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	var messages []string
	for _, r := range records {
		if strings.Contains(string(r), "How Pockode drives this work") {
			messages = append(messages, string(r))
		}
	}
	if len(messages) != 2 {
		t.Fatalf("recorded %d work messages, want a kickoff and a restart", len(messages))
	}
	for i, want := range [][]string{
		{"the first instructions", "the first brief", "Step 1 of 2", "build it", `"step":{"current":1,"total":2}`},
		{instructions, brief, "Step 2 of 3", "check it twice", `"step":{"current":2,"total":3}`},
	} {
		for _, text := range want {
			if !strings.Contains(messages[i], text) {
				t.Errorf("message %d lacks %q:\n%s", i, text, messages[i])
			}
		}
	}
}
