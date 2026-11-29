package worktree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pockode/server/internal/pathutil"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/watch"
)

var (
	ErrNotGitRepo           = errors.New("not a git repository")
	ErrWorktreeNotFound     = errors.New("worktree not found")
	ErrMainWorktree         = errors.New("cannot delete main worktree")
	ErrWorktreeAlreadyExist = errors.New("worktree already exists")
)

type Info struct {
	// Name is branch-shaped: segments joined by `/` on every platform (see
	// namePath), so the same worktree has the same name in the UI, in work
	// items and as the default branch, whatever OS the server runs on.
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	IsMain bool   `json:"is_main"`
}

// namePath is a worktree name as the native relative path it occupies, both
// below the worktrees directory and below the worktrees data directory. The
// way back is filepath.ToSlash on the path relative to either.
func namePath(name string) string {
	return filepath.FromSlash(name)
}

// ValidateName refuses a name for a new worktree that the listing would not
// give back as it was written, so that whoever names a worktree finds it again
// under that name:
//
//   - a `\`, a separator in the path on Windows and so listed back as `/`
//     there (git refuses it in a branch name anyway, which is what a name is
//     shaped as);
//   - a spelling that is not the clean one — `fix//foo`, `fix/./foo`, `fix/`
//     — which the path cleans away;
//   - anything that is not a directory of its own inside the worktrees
//     directory: `.`, `..`, an absolute path, a Windows device name
//     (filepath.IsLocal).
func ValidateName(name string) error {
	if strings.Contains(name, `\`) {
		return fmt.Errorf("invalid worktree name %q: use / to separate segments", name)
	}
	if name == "." || !filepath.IsLocal(namePath(name)) {
		return fmt.Errorf("invalid worktree name %q: path traversal detected", name)
	}
	if path.Clean(name) != name {
		return fmt.Errorf("invalid worktree name %q: write it as %q", name, path.Clean(name))
	}
	return nil
}

// Registry manages worktree discovery with TTL-based caching.
type Registry struct {
	mainDir string
	dataDir string

	// baseDirProvider returns the configured worktree base directory, or "" to
	// use the default alongside the repository. It is read on every worktree
	// operation so runtime settings changes take effect without a restart.
	baseDirProvider func() string

	cacheMu   sync.RWMutex
	cache     map[string]Info
	isGitRepo bool
	cacheTime time.Time
	cacheTTL  time.Duration

	// lastFailure is git's account of why the last listing failed, kept so a
	// repeated failure is logged once rather than on every poll.
	lastFailure string
}

// worktreeListTimeout bounds `git worktree list`, which is local and normally
// instant. A git stuck on a lock would otherwise hold cacheMu, and with it every
// RPC that resolves a worktree, for as long as it hangs. A var so a test can
// time out without waiting ten seconds.
var worktreeListTimeout = 10 * time.Second

// worktreeListCommand builds the `git worktree list` command. A var so a test
// can count reads where they are made, in this process: a stand-in git that
// records itself can be killed by the timeout before it gets to record anything.
var worktreeListCommand = exec.CommandContext

func NewRegistry(mainDir, dataDir string) *Registry {
	// Resolve symlinks for consistent path comparison (e.g., /var -> /private/var on macOS)
	if resolved, err := filepath.EvalSymlinks(mainDir); err == nil {
		mainDir = resolved
	}

	return &Registry{
		mainDir:  mainDir,
		dataDir:  dataDir,
		cache:    make(map[string]Info),
		cacheTTL: 3 * time.Second,
	}
}

func (r *Registry) IsGitRepo() bool {
	r.refreshIfNeeded()
	r.cacheMu.RLock()
	defer r.cacheMu.RUnlock()
	return r.isGitRepo
}

// IsGitRepoFresh is IsGitRepo read from git now rather than from the TTL
// cache, for a decision that sticks: an agent that has just run `git init`
// must not be told there is no repository for up to cacheTTL longer.
func (r *Registry) IsGitRepoFresh() bool {
	r.invalidateCache()
	return r.IsGitRepo()
}

func (r *Registry) MainDir() string {
	return r.mainDir
}

// CheckSetupHook reports why the next Create would skip the setup hook, or nil
// if it would run.
func (r *Registry) CheckSetupHook() *SetupHookSkip {
	return CheckSetupHook(r.dataDir)
}

// SetBaseDirProvider wires a source for the configurable worktree base
// directory. The provider returns a value validated at the settings boundary:
// absolute, `./`/`../` (repo-relative), `~`/`~/...` (home-relative), or "" for
// the default. expandBaseDir turns it into an absolute path.
func (r *Registry) SetBaseDirProvider(provider func() string) {
	r.baseDirProvider = provider
}

func (r *Registry) worktreesDir() string {
	if r.baseDirProvider != nil {
		if base := r.baseDirProvider(); base != "" {
			return resolveExistingPrefix(r.expandBaseDir(base))
		}
	}
	dirname := filepath.Base(r.mainDir)
	return filepath.Join(filepath.Dir(r.mainDir), dirname+"-worktrees")
}

// expandBaseDir turns a configured base directory into an absolute path.
// It mirrors the prefixes accepted by settings.ValidateWorktreeBaseDir:
//   - `~`/`~/...`  → relative to the user's home directory
//   - absolute     → used as-is
//   - `./`/`../`   → relative to the repository root (main worktree)
func (r *Registry) expandBaseDir(base string) string {
	base = settings.NormalizeWorktreeBaseDir(base)

	if rest, ok := pathutil.TrimTildePrefix(base); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			// Home directory is unknown; fall back to a cleaned literal so the
			// path stays deterministic rather than silently using the default.
			return filepath.Clean(base)
		}
		return filepath.Join(home, rest)
	}
	if filepath.IsAbs(base) {
		return filepath.Clean(base)
	}
	return filepath.Join(r.mainDir, base)
}

// resolveExistingPrefix resolves symlinks in the longest existing prefix of
// path and re-appends the not-yet-created remainder. The configured base dir
// may not exist yet (git creates it on first worktree add), yet
// `git worktree list` reports fully symlink-resolved paths — so discovery must
// compare against a resolved base, otherwise managed worktrees created under a
// symlinked base (e.g. macOS /var -> /private/var) are mistaken for external
// ones and silently disappear.
func resolveExistingPrefix(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		// Reached the filesystem root without finding an existing ancestor.
		return path
	}
	return filepath.Join(resolveExistingPrefix(parent), filepath.Base(path))
}

// Resolve returns the full path for a worktree name (empty string = main worktree).
func (r *Registry) Resolve(name string) (string, error) {
	if name == "" {
		return r.mainDir, nil
	}

	r.refreshIfNeeded()

	r.cacheMu.RLock()
	isGitRepo := r.isGitRepo
	info, ok := r.cache[name]
	r.cacheMu.RUnlock()

	if !isGitRepo {
		return "", ErrNotGitRepo
	}
	if !ok {
		return "", ErrWorktreeNotFound
	}

	return info.Path, nil
}

func (r *Registry) List() []Info {
	list, _ := r.ListState()
	return list
}

// ListState is List together with whether the project is a git repository,
// both from the same read of git, so a list of main alone can be told apart
// from a project with no repository to hold any other worktree.
func (r *Registry) ListState() ([]Info, bool) {
	r.refreshIfNeeded()

	r.cacheMu.RLock()
	defer r.cacheMu.RUnlock()

	result := make([]Info, 0, len(r.cache))

	if main, ok := r.cache[""]; ok {
		result = append(result, main)
	}
	for name, info := range r.cache {
		if name != "" {
			result = append(result, info)
		}
	}

	return result, r.isGitRepo
}

// WorkDirs is the directory of every worktree List gives, main included.
func (r *Registry) WorkDirs() []string {
	list := r.List()
	dirs := make([]string, len(list))
	for i, info := range list {
		dirs[i] = info.Path
	}
	return dirs
}

// Create adds a worktree and runs the setup hook in it. The returned
// SetupHookSkip is non-nil when the worktree exists but its setup hook could not
// run, which the caller must report: the worktree is otherwise indistinguishable
// from one that was fully set up.
func (r *Registry) Create(name, branch, baseBranch string) (Info, *SetupHookSkip, error) {
	if name == "" {
		return Info{}, nil, errors.New("name cannot be empty")
	}
	if branch == "" {
		return Info{}, nil, errors.New("branch cannot be empty")
	}

	if err := ValidateName(name); err != nil {
		return Info{}, nil, err
	}

	worktreesDir := r.worktreesDir()
	worktreePath := filepath.Join(worktreesDir, namePath(name))

	r.refreshIfNeeded()

	r.cacheMu.RLock()
	isGitRepo := r.isGitRepo
	_, exists := r.cache[name]
	r.cacheMu.RUnlock()

	if !isGitRepo {
		return Info{}, nil, ErrNotGitRepo
	}
	if exists {
		return Info{}, nil, ErrWorktreeAlreadyExist
	}

	// Try without -b first (works for existing local/remote branches),
	// fall back to -b for new branches.
	cmd := exec.Command("git", "worktree", "add", worktreePath, branch)
	cmd.Dir = r.mainDir
	if _, err := cmd.CombinedOutput(); err != nil {
		// Create new branch: git worktree add -b <branch> <path> [<base>]
		args := []string{"worktree", "add", "-b", branch, worktreePath}
		if baseBranch != "" {
			args = append(args, baseBranch)
		}
		cmd = exec.Command("git", args...)
		cmd.Dir = r.mainDir
		if output, err := cmd.CombinedOutput(); err != nil {
			return Info{}, nil, fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(string(output)))
		}
	}

	r.invalidateCache()
	r.refreshIfNeeded()

	r.cacheMu.RLock()
	info, ok := r.cache[name]
	r.cacheMu.RUnlock()

	if !ok {
		return Info{}, nil, errors.New("worktree created but not found in list")
	}

	skipped, err := RunSetupHook(r.dataDir, r.mainDir, info.Path, name)
	if err != nil {
		if delErr := r.Delete(name); delErr != nil {
			slog.Warn("failed to cleanup worktree after setup hook failure", "name", name, "error", delErr)
		}
		return Info{}, nil, fmt.Errorf("setup hook failed: %w", err)
	}

	return info, skipped, nil
}

// EnsureWorktree makes the worktree named name usable, creating it when it does
// not exist yet. The branch defaults to the name, which is the same default the
// create UI applies, so a caller who has only a name does not have to invent a
// branch. It reports whether it created the worktree, and hands back the
// SetupHookSkip from Create for the same reason Create returns it: a worktree
// whose setup hook never ran is indistinguishable from a prepared one.
func (r *Registry) EnsureWorktree(name string) (bool, *SetupHookSkip, error) {
	if name == "" {
		return false, nil, errors.New("name cannot be empty")
	}

	// Decide on a fresh listing rather than the TTL cache: a worktree created
	// seconds ago (by the UI, or by another agent) would otherwise read as
	// missing here and send Create at a path git already has, failing a start
	// that should have been a no-op.
	r.invalidateCache()

	_, err := r.Resolve(name)
	if err == nil {
		return false, nil, nil
	}
	if !errors.Is(err, ErrWorktreeNotFound) {
		return false, nil, err
	}

	_, skip, err := r.Create(name, name, "")
	if err != nil {
		return false, nil, err
	}
	return true, skip, nil
}

func (r *Registry) Delete(name string) error {
	if name == "" {
		return ErrMainWorktree
	}

	r.refreshIfNeeded()

	r.cacheMu.RLock()
	isGitRepo := r.isGitRepo
	info, ok := r.cache[name]
	r.cacheMu.RUnlock()

	if !isGitRepo {
		return ErrNotGitRepo
	}
	if !ok {
		return ErrWorktreeNotFound
	}

	cmd := exec.Command("git", "worktree", "remove", "--force", info.Path)
	cmd.Dir = r.mainDir
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove: %w: %s", err, strings.TrimSpace(string(output)))
	}

	r.invalidateCache()

	return nil
}

func (r *Registry) refreshIfNeeded() {
	r.cacheMu.RLock()
	needsRefresh := time.Since(r.cacheTime) > r.cacheTTL
	r.cacheMu.RUnlock()

	if needsRefresh {
		r.refresh()
	}
}

func (r *Registry) invalidateCache() {
	r.cacheMu.Lock()
	r.cacheTime = time.Time{}
	r.cacheMu.Unlock()
}

func (r *Registry) refresh() {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()

	if time.Since(r.cacheTime) <= r.cacheTTL {
		return
	}

	if _, err := r.readLocked(context.Background()); err != nil {
		slog.Warn("worktree list unavailable, keeping the previous one", "mainDir", r.mainDir, "error", err)
		// The previous answer stands for another TTL: a git stuck on a lock would
		// otherwise make every caller queued behind cacheMu wait out its own
		// timeout in turn.
		r.cacheTime = time.Now()
	}
}

// Refresh re-reads the worktree list from git whatever the cache's age, and
// reports what it read. The worktree watcher polls through it, so by the time a
// client hears worktree.changed the cache already holds the change: a
// worktree.list sent in answer cannot be served a listing older than the
// notification that prompted it.
//
// It fails only when ctx ended the read. A git that was killed has said nothing
// about the repository, so the cache keeps what it last knew instead of
// reporting the project as not a git repository.
func (r *Registry) Refresh(ctx context.Context) (watch.WorktreeState, error) {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()

	return r.readLocked(ctx)
}

func (r *Registry) readLocked(ctx context.Context) (watch.WorktreeState, error) {
	ctx, cancel := context.WithTimeout(ctx, worktreeListTimeout)
	defer cancel()

	// --no-optional-locks: a read-only poll must not take .git/index.lock and
	// collide with the git the user or an agent is running at the same moment.
	cmd := worktreeListCommand(ctx, "git", "--no-optional-locks", "worktree", "list", "--porcelain")
	cmd.Dir = r.mainDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return watch.WorktreeState{}, fmt.Errorf("git worktree list in %s: %w", r.mainDir, ctxErr)
	}

	if err != nil {
		// Not a git repository, or git is missing or refuses the directory
		// (dubious ownership). Either way no git feature can work here, so all of
		// them read as "not a git repository" — but only the first case is
		// ordinary, and the log is the one place the others can be told apart.
		if failure := strings.TrimSpace(stderr.String()) + " (" + err.Error() + ")"; failure != r.lastFailure {
			r.lastFailure = failure
			slog.Info("project is not usable as a git repository", "mainDir", r.mainDir, "reason", failure)
		}
		r.isGitRepo = false
		r.cache = map[string]Info{
			"": {Name: "", Path: r.mainDir, Branch: "", IsMain: true},
		}
		r.cacheTime = time.Now()
		return watch.WorktreeState{}, nil
	}

	r.lastFailure = ""
	r.isGitRepo = true
	r.cache = r.parseWorktreeList(string(output))
	r.cacheTime = time.Now()
	return watch.WorktreeState{IsGitRepo: true, Fingerprint: string(output)}, nil
}

// parseWorktreeList turns `git worktree list --porcelain` output into the cache,
// keyed by worktree name, dropping worktrees Pockode does not manage.
func (r *Registry) parseWorktreeList(output string) map[string]Info {
	worktrees := make(map[string]Info)

	var currentPath, currentBranch string
	worktreesDir := r.worktreesDir()

	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "worktree ") {
			// New worktree entry; reset state.
			//
			// git reports paths with forward slashes on every platform, while
			// the paths we compare against are native. Without converting, no
			// Windows worktree ever matches — not even the main one — and the
			// whole list is discarded as external.
			currentPath = filepath.FromSlash(strings.TrimPrefix(line, "worktree "))
			currentBranch = ""
		} else if strings.HasPrefix(line, "branch ") {
			branch := strings.TrimPrefix(line, "branch ")
			if strings.HasPrefix(branch, "refs/heads/") {
				currentBranch = strings.TrimPrefix(branch, "refs/heads/")
			} else {
				currentBranch = branch
			}
		} else if line == "" && currentPath != "" {
			if info := r.createInfo(currentPath, currentBranch, worktreesDir); info != nil {
				worktrees[info.Name] = *info
			}
			currentPath = ""
			currentBranch = ""
		}
	}

	if currentPath != "" {
		if info := r.createInfo(currentPath, currentBranch, worktreesDir); info != nil {
			worktrees[info.Name] = *info
		}
	}

	return worktrees
}

// createInfo returns Info for a worktree path.
// Returns nil if the worktree should be skipped (external worktrees not managed by Pockode).
func (r *Registry) createInfo(path, branch, worktreesDir string) *Info {
	isMain := pathutil.Equal(path, r.mainDir)

	var name string
	if !isMain {
		child, inside := pathutil.ChildName(path, worktreesDir)
		if !inside {
			// External worktree: skip
			return nil
		}
		name = filepath.ToSlash(child)
	}

	return &Info{
		Name:   name,
		Path:   path,
		Branch: branch,
		IsMain: isMain,
	}
}
