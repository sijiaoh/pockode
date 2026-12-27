package claude

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/session"
)

// A workflow agent's messages are never on the CLI's stdout. It writes them,
// as the agent goes, to a file of its own:
//
//	<config dir>/projects/<project>/<session>/subagents/workflows/<run id>/agent-<agent id>.jsonl
//
// It is the CLI's file in the CLI's internal format, read when somebody opens
// the agent and never copied: one can be tens of megabytes. This file finds and
// opens it, agent_record_window.go picks the lines of one read, and
// agent_record_lines.go says what a line means.

var (
	// ErrRecordGone is a record that is not there: the CLI deletes old ones,
	// and one made on another machine never was.
	ErrRecordGone = errors.New("the agent's record is not there")
	// ErrRecordFormat is a record with lines none of which this version can read.
	ErrRecordFormat = errors.New("the agent's record is in an unknown format")
	// ErrRecordEmpty is a record with nothing in it yet.
	ErrRecordEmpty = errors.New("the agent's record is empty")
	// ErrRecordCursor is a cursor that is not a place in the record.
	ErrRecordCursor = errors.New("the cursor is not a place in the agent's record")
	// ErrRecordImage is an image that is not where its name says.
	ErrRecordImage = errors.New("the image is not in the agent's record")
	// ErrRecordRefused is a record that would not be the file it should be.
	ErrRecordRefused = errors.New("refused to open the agent's record")
)

// AgentRecord names the record of one workflow agent. Run is the launch's own
// report and AgentID the CLI's id for the agent, both out of what Pockode kept
// of the run, never from a client.
type AgentRecord struct {
	Run     agent.WorkflowReport
	AgentID string
}

// recordName is what a run id or an agent id may be. It becomes part of a file
// name, so it can hold no separator and no dot.
var recordName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// recordReads bounds how many records are read at once in this process: one
// read can hold a line of agent.MaxLineBytes and go through tens of megabytes.
var recordReads = make(chan struct{}, 3)

// ReadAgentRecord reads one part of a workflow agent's record. Its errors are
// the ErrRecord ones, ctx's, and the file system's.
func ReadAgentRecord(ctx context.Context, profiles *cliprofile.Store, record AgentRecord, read RecordRead) (part RecordPart, err error) {
	err = withAgentRecord(ctx, profiles, record, func(f io.ReaderAt, size int64) error {
		part, err = readRecord(ctx, f, size, read)
		return err
	})
	return part, err
}

// ReadAgentRecordImage reads one image of a workflow agent's record, named by
// the agent.FileBlock.RecordImage of a part read before. Its errors are
// ReadAgentRecord's, and ErrRecordImage.
func ReadAgentRecordImage(ctx context.Context, profiles *cliprofile.Store, record AgentRecord, image string) (data []byte, err error) {
	err = withAgentRecord(ctx, profiles, record, func(f io.ReaderAt, size int64) error {
		data, err = readRecordImage(ctx, f, size, image)
		return err
	})
	return data, err
}

func withAgentRecord(ctx context.Context, profiles *cliprofile.Store, record AgentRecord, read func(f io.ReaderAt, size int64) error) error {
	select {
	case recordReads <- struct{}{}:
		defer func() { <-recordReads }()
	case <-ctx.Done():
		return ctx.Err()
	}
	f, size, err := openAgentRecord(profiles, record)
	if err != nil {
		return err
	}
	defer f.Close()
	return read(f, size)
}

// path is where the record is inside a projects directory, slash-separated.
//
// The directory came from the CLI's output, so it is not opened as it stands:
// only the part of it below "projects" is used, which has to have the one shape
// a run's directory has, and it is looked up in the directories Claude is known
// to keep projects in. That also finds the record of a run made under a profile
// since removed, whose projects were the default profile's all along.
func (r AgentRecord) path() (string, error) {
	if !recordName.MatchString(r.AgentID) || !recordName.MatchString(r.Run.RunID) {
		return "", fmt.Errorf("%w: its id has an unexpected form", ErrRecordRefused)
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(r.Run.TranscriptDir)), "/")
	if len(parts) < 6 {
		return "", fmt.Errorf("%w: it is not in a Claude projects directory", ErrRecordRefused)
	}
	parts = parts[len(parts)-6:]
	if parts[0] != "projects" || parts[3] != "subagents" || parts[4] != "workflows" || parts[5] != r.Run.RunID {
		return "", fmt.Errorf("%w: it is not in a Claude projects directory", ErrRecordRefused)
	}
	rel := path.Join(append(parts[1:], "agent-"+r.AgentID+".jsonl")...)
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("%w: it is not in a Claude projects directory", ErrRecordRefused)
	}
	return rel, nil
}

func openAgentRecord(profiles *cliprofile.Store, record AgentRecord) (*os.File, int64, error) {
	rel, err := record.path()
	if err != nil {
		return nil, 0, err
	}
	dirs, err := projectsDirs(profiles)
	if err != nil {
		return nil, 0, err
	}
	for _, dir := range dirs {
		f, size, err := openRecordIn(dir, filepath.FromSlash(rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return f, size, err
	}
	return nil, 0, ErrRecordGone
}

// projectsDirs are the directories Claude keeps its projects in: the default
// profile's, and every other's, which is a link to it unless something was in
// the link's way.
func projectsDirs(profiles *cliprofile.Store) ([]string, error) {
	ids, err := profiles.IDs(session.AgentTypeClaude)
	if err != nil {
		return nil, fmt.Errorf("list the Claude profiles: %w", err)
	}
	var dirs []string
	for _, id := range ids {
		dir, err := cliprofile.DefaultDir(session.AgentTypeClaude)
		if id != "" {
			dir, err = profiles.Dir(session.AgentTypeClaude, id)
		}
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, filepath.Join(dir, "projects"))
	}
	return dirs, nil
}

// openRecordIn opens rel, which cannot lead out of dir: not by its name, and not
// through a link in it either.
func openRecordIn(dir, rel string) (*os.File, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()

	// A link in the record's place is some other file, even one inside dir.
	named, err := root.Lstat(rel)
	if err != nil {
		return nil, 0, err
	}
	if !named.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: it is not a regular file", ErrRecordRefused)
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|contents.OpenNonBlock, 0)
	if err != nil {
		return nil, 0, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(named, opened) {
		err = fmt.Errorf("%w: it was replaced while being opened", ErrRecordRefused)
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, opened.Size(), nil
}

// quiet is what the stream's parser logs to when it reads a record: its notes
// can quote the line, and a record's contents belong in no log.
var quiet = slog.New(slog.DiscardHandler)
