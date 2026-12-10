package watch

// Watcher defines the common interface for all watchers.
// Subscribe is not included as each watcher has different parameter and return
// types based on what it monitors.
type Watcher interface {
	Start() error
	Stop()
	Unsubscribe(id string)
}

var (
	_ Watcher = (*FSWatcher)(nil)
	_ Watcher = (*GitWatcher)(nil)
	_ Watcher = (*GitDiffWatcher)(nil)
	_ Watcher = (*WorktreeWatcher)(nil)
	_ Watcher = (*SessionListWatcher)(nil)
	_ Watcher = (*SessionDetailWatcher)(nil)
	_ Watcher = (*SettingsWatcher)(nil)
	_ Watcher = (*ChatMessagesWatcher)(nil)
	_ Watcher = (*WorkListWatcher)(nil)
	_ Watcher = (*WorkDetailWatcher)(nil)
	_ Watcher = (*AgentRoleListWatcher)(nil)
	_ Watcher = (*CLILoginWatcher)(nil)
	_ Watcher = (*CLIUpdateWatcher)(nil)
	_ Watcher = (*RemoteURLWatcher)(nil)
	_ Watcher = (*CloudLinkWatcher)(nil)
	_ Watcher = (*ShellListWatcher)(nil)
	_ Watcher = (*ShellWatcher)(nil)
)
