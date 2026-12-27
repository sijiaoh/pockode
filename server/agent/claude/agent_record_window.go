package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

const (
	// DefaultRecordLimit is how many of a record's messages a read gets when it
	// does not say, and MaxRecordLimit the most it can ask for.
	DefaultRecordLimit = 50
	MaxRecordLimit     = 200

	// recordChunk is how much of the file is looked through at a time for the
	// ends of its lines.
	recordChunk = 256 << 10
	// recordScan is how much of the file one read goes through before it hands
	// over what it has. Measured, the newest 50 messages took at most 20 MB,
	// nearly all of it images and lines the CLI writes for itself.
	recordScan = 64 << 20
	// recordPageSize is how much text and input one read sends before it stops
	// at the message it is on.
	recordPageSize = 1 << 20
	// extraLines and extraLineSize bound what a read takes in past its limit so
	// as not to part a call from its result. Past twice recordPageSize only the
	// beginning of a line's text is sent, so that the pair still says how the
	// call ended however much its neighbours hold.
	extraLines    = 1000
	extraLineSize = 1 << 10
	// clockScan is how far back the message before a read is looked for, only
	// to say how long the first thinking in it took.
	clockScan = 1 << 20
	// recordEnds is how much of either end of a line too long to be read is.
	recordEnds = 4 << 10

	// lineItems is how many ids a line of the file has for its items. An id is
	// the line's place times this, plus the block's own place: the same item has
	// the same id in every read, ids grow along the record, and one stays exact
	// as a JavaScript number in a file of up to 8 TB.
	lineItems = 1024
	// maxLineEvents leaves the first id of a line unused, since an item's seq
	// cannot be 0, and the last for a remark on the line.
	maxLineEvents = lineItems - 2
)

// RecordRead is which part of a record to read: the newest, or with one of the
// two cursors an earlier read handed out, what comes before or after it.
type RecordRead struct {
	Before, After *int64
	// Limit is in messages; zero is DefaultRecordLimit.
	Limit int
	// Running says the agent is still at work, so that a call with no result is
	// one it is making rather than one that was cut short.
	Running bool
}

// RecordPart is one part of a record, in the items a session's transcript is
// made of, oldest first. An item has the same id in every part it is in, and one
// that comes again replaces the one before: a call whose result has arrived
// since. None has a seq, which names a place in a session's history.
type RecordPart struct {
	Items []projection.PageItem
	// Prompt is what the agent was asked, in the part that has the record's
	// beginning.
	Prompt string
	// HasMore says there is more before this part, and Before is its cursor.
	// Not said of a part read with After.
	HasMore bool
	Before  int64
	// After is the cursor of what comes after this part, and HasNewer that some
	// of it is there already. Not said of a part read with Before.
	After    int64
	HasNewer bool
}

// readRecord reads one part of a record of size bytes. Whatever is behind the
// last line end is a line still being written, and is left for a later read.
func readRecord(ctx context.Context, file io.ReaderAt, size int64, read RecordRead) (RecordPart, error) {
	limit := read.Limit
	switch {
	case limit <= 0:
		limit = DefaultRecordLimit
	case limit > MaxRecordLimit:
		limit = MaxRecordLimit
	}
	w := &recordWindow{ctx: ctx, file: file, known: map[string]bool{}, open: map[string]bool{}, waiting: map[string]bool{}}
	tail, err := w.lineStart(size + 1)
	if err != nil {
		return RecordPart{}, err
	}
	for _, cursor := range []*int64{read.Before, read.After} {
		if cursor == nil {
			continue
		}
		if err := w.checkCursor(*cursor, tail); err != nil {
			return RecordPart{}, err
		}
	}

	switch {
	case read.After != nil:
		return w.newer(*read.After, tail, limit, read.Running)
	case read.Before != nil:
		return w.older(*read.Before, limit)
	}

	if tail == 0 {
		return RecordPart{}, ErrRecordEmpty
	}
	part, err := w.newest(tail, limit, read.Running)
	if err != nil {
		return RecordPart{}, err
	}
	if len(w.lines) == 0 && !w.recognised {
		known := false
		if part.HasMore {
			// Nothing in all that was gone through; the first line of a
			// record is the prompt.
			if known, err = w.beginsReadable(tail); err != nil {
				return RecordPart{}, err
			}
		}
		if !known {
			return RecordPart{}, ErrRecordFormat
		}
	}
	return part, nil
}

// recordWindow is the lines of one read.
type recordWindow struct {
	ctx  context.Context
	file io.ReaderAt

	// chunk is the piece of the file last looked through, from chunkAt.
	chunk   []byte
	chunkAt int64
	line    []byte

	// lines are the shown ones of the window, oldest first, and start is where
	// the window begins, which can be ahead of the first of them.
	lines []recordLine
	start int64
	// recognised says some line gone through was of a known kind.
	recognised bool
	scanned    int64
	size       int
	// known are the calls made in the window, and open the ones answered in it
	// and made before it.
	known, open map[string]bool
	// message is the model's message newer is in, and waiting its calls not
	// answered yet.
	message string
	waiting map[string]bool
	// since is when the message before the window was written, if it was found.
	since time.Time
}

func (w *recordWindow) newest(tail int64, limit int, running bool) (RecordPart, error) {
	w.start = tail
	if err := w.back(limit); err != nil {
		return RecordPart{}, err
	}
	part, pending := w.part(running)
	part.HasMore, part.Before = w.start > 0, w.start
	part.After = min(tail, pending)
	return part, nil
}

func (w *recordWindow) older(before int64, limit int) (RecordPart, error) {
	w.start = before
	if err := w.back(limit); err != nil {
		return RecordPart{}, err
	}
	// The agent has gone on past everything here.
	part, _ := w.part(false)
	part.HasMore, part.Before = w.start > 0, w.start
	return part, nil
}

func (w *recordWindow) newer(after, tail int64, limit int, running bool) (RecordPart, error) {
	w.start = after
	pos := after
	// Not stopping between a call and its result: a cursor put behind the call
	// would leave it running for good if no result ever comes.
	for pos < tail && (w.wants(limit) || (len(w.waiting) > 0 && w.mayExtend(limit))) {
		end, err := w.lineEnd(pos)
		if err != nil {
			return RecordPart{}, err
		}
		line, err := w.read(pos, end)
		if err != nil {
			return RecordPart{}, err
		}
		if line.shown {
			w.lines = append(w.lines, line)
			w.size += line.size
			w.take(line)
			w.wait(line)
		}
		w.scanned += end - pos
		pos = end
	}
	// A result can answer a call from before the cursor; the call is sent again,
	// with it.
	if err := w.back(0); err != nil {
		return RecordPart{}, err
	}
	part, pending := w.part(running)
	part.After, part.HasNewer = pos, pos < tail
	if !part.HasNewer {
		part.After = min(pos, pending)
	}
	return part, nil
}

// back takes lines in ahead of the window: limit of them, and then as many as it
// takes to have the call of every result and, unless limit is 0, the whole of
// the message the window begins in, all within bounds.
func (w *recordWindow) back(limit int) error {
	pos, idle := w.start, int64(0)
	for pos > 0 {
		within := w.mayExtend(limit)
		wanted := w.wants(limit) || (len(w.open) > 0 && within)
		if !wanted && (!within || idle >= clockScan) {
			return nil
		}
		start, err := w.lineStart(pos)
		if err != nil {
			return err
		}
		line, err := w.read(start, pos)
		if err != nil {
			return err
		}
		if !wanted && line.shown {
			if limit == 0 || !within || line.message == "" || len(w.lines) == 0 || line.message != w.lines[0].message {
				w.since = line.at
				return nil
			}
			wanted = true
		}
		if wanted {
			w.start = start
			w.scanned += pos - start
		} else {
			idle += pos - start
		}
		if line.shown {
			w.lines = slices.Insert(w.lines, 0, line)
			w.size += line.size
			w.take(line)
		}
		pos = start
	}
	return nil
}

func (w *recordWindow) wants(limit int) bool {
	return len(w.lines) < limit && w.size < recordPageSize && w.scanned < recordScan
}

func (w *recordWindow) mayExtend(limit int) bool {
	return len(w.lines) < limit+extraLines && w.scanned < 2*recordScan
}

func (w *recordWindow) wait(line recordLine) {
	if line.message != "" && line.message != w.message {
		w.message = line.message
		clear(w.waiting)
	}
	for _, id := range line.calls {
		w.waiting[id] = true
	}
	for _, id := range line.results {
		delete(w.waiting, id)
	}
}

func (w *recordWindow) take(line recordLine) {
	for _, id := range line.calls {
		w.known[id] = true
		delete(w.open, id)
	}
	for _, id := range line.results {
		if !w.known[id] {
			w.open[id] = true
		}
	}
}

// part is the window as items, and where the oldest line is that makes a call
// the agent is still waiting on: past every line when it waits on none.
//
// The lines go through the parser and the fold a session's own transcript goes
// through, so a call and its result make the same item here as there.
func (w *recordWindow) part(running bool) (RecordPart, int64) {
	const none = int64(1<<63 - 1)
	var out RecordPart
	fold := projection.New(session.AgentTypeClaude)
	clock := &thinkingClock{}
	if !w.since.IsZero() {
		clock.messageSent(w.since)
	}
	var notes []projection.PageItem
	// pending are the calls not answered yet, by where they were made.
	type call struct {
		at      int64
		message string
	}
	pending := map[string]call{}
	for i, line := range w.lines {
		if i == 0 && w.start == 0 && line.text != "" {
			out.Prompt = line.text
			clock.messageSent(line.at)
		}
		if line.message != "" {
			// The model is asked again only with every call of its last message
			// answered, so one that is not will not be: the agent was cut short
			// there and resumed.
			for id, c := range pending {
				if c.message != line.message {
					delete(pending, id)
				}
			}
		}
		for _, id := range line.calls {
			pending[id] = call{at: line.start, message: line.message}
		}
		orphan := false
		for _, id := range line.results {
			delete(pending, id)
			orphan = orphan || w.open[id]
		}
		for n, ev := range line.events {
			if !line.at.IsZero() {
				ev, _ = clock.observe(agent.ObserveAt(ev, line.at), line.at)
			}
			if raw, ok := historyLine(ev, line.start*lineItems+int64(n)+1); ok {
				fold.Append(raw)
			}
		}
		if line.omitted || orphan {
			notes = append(notes, recordNote(line.start, projection.RecordNoteOmitted))
		}
		if line.compacted {
			// The compaction took its own time, which is not thinking.
			clock.markLocked("", line.at)
			notes = append(notes, recordNote(line.start, projection.RecordNoteCompacted))
		}
	}

	oldest := none
	if running {
		for _, c := range pending {
			oldest = min(oldest, c.at)
		}
	}
	for _, item := range fold.Items() {
		item.ID, item.Seq, item.LastSeq = int(item.Seq), session.NoHistorySeq, session.NoHistorySeq
		if tool := item.Tool; tool != nil {
			if _, waiting := pending[tool.ToolUseID]; tool.Status == projection.ItemRunning && !(running && waiting) {
				tool.Status = projection.ItemInterrupted
			}
			if tool.Result != nil {
				result := *tool.Result
				result.Seq = session.NoHistorySeq
				tool.Result = &result
			}
		}
		out.Items = append(out.Items, item)
	}
	out.Items = append(out.Items, notes...)
	slices.SortStableFunc(out.Items, func(a, b projection.PageItem) int { return a.ID - b.ID })
	return out, oldest
}

// historyLine is ev as the fold takes it: a line of a history, at seq and in no
// turn.
func historyLine(ev agent.AgentEvent, seq int64) (json.RawMessage, bool) {
	record, err := json.Marshal(ev.Encode())
	if err != nil {
		return nil, false
	}
	line, err := session.TaggedHistoryRecord(record, session.HistorySeq(seq), session.NoTurn)
	return line, err == nil
}

func recordNote(start int64, kind projection.RecordNoteKind) projection.PageItem {
	return projection.PageItem{
		ID:         int(start*lineItems + lineItems - 1),
		Kind:       projection.KindRecordNote,
		RecordNote: &projection.RecordNoteItem{Kind: kind},
	}
}

func (w *recordWindow) checkCursor(cursor, tail int64) error {
	if cursor < 0 || cursor > tail {
		return fmt.Errorf("%w: %d", ErrRecordCursor, cursor)
	}
	if cursor == 0 {
		return nil
	}
	var end [1]byte
	if err := w.readAt(end[:], cursor-1); err != nil {
		return err
	}
	if end[0] != '\n' {
		return fmt.Errorf("%w: %d", ErrRecordCursor, cursor)
	}
	return nil
}

// beginsReadable says the record's first line is one this version knows.
func (w *recordWindow) beginsReadable(tail int64) (bool, error) {
	if tail == 0 {
		return false, nil
	}
	end, err := w.lineEnd(0)
	if err != nil {
		return false, err
	}
	line, err := w.read(0, end)
	return line.recognised, err
}

// read is the line from start to end, its line end included.
func (w *recordWindow) read(start, end int64) (recordLine, error) {
	length := end - start - 1
	var line recordLine
	if length > agent.MaxLineBytes {
		head, tail := make([]byte, recordEnds), make([]byte, recordEnds)
		if err := w.readAt(head, start); err != nil {
			return recordLine{}, err
		}
		if err := w.readAt(tail, end-1-recordEnds); err != nil {
			return recordLine{}, err
		}
		line = hugeRecordLine(start, head, tail)
	} else {
		w.line = slices.Grow(w.line[:0], int(length))[:length]
		if err := w.readAt(w.line, start); err != nil {
			return recordLine{}, err
		}
		budget := maxRecordLine
		if w.size >= 2*recordPageSize {
			budget = extraLineSize
		}
		line = parseRecordLine(start, w.line, budget)
	}
	w.recognised = w.recognised || line.recognised
	return line, nil
}

// lineStart is where the line begins whose end, line end included, is end.
func (w *recordWindow) lineStart(end int64) (int64, error) {
	for pos := end - 1; pos > 0; {
		if pos <= w.chunkAt || pos > w.chunkAt+int64(len(w.chunk)) {
			from := max(0, pos-recordChunk)
			if err := w.load(from, pos-from); err != nil {
				return 0, err
			}
			if int64(len(w.chunk)) < pos-from {
				return 0, io.ErrUnexpectedEOF
			}
		}
		if i := bytes.LastIndexByte(w.chunk[:pos-w.chunkAt], '\n'); i >= 0 {
			return w.chunkAt + int64(i) + 1, nil
		}
		pos = w.chunkAt
	}
	return 0, nil
}

// lineEnd is where the line that begins at start ends, line end included. There
// has to be one.
func (w *recordWindow) lineEnd(start int64) (int64, error) {
	for pos := start; ; {
		if pos < w.chunkAt || pos >= w.chunkAt+int64(len(w.chunk)) {
			if err := w.load(pos, recordChunk); err != nil {
				return 0, err
			}
			if len(w.chunk) == 0 {
				return 0, io.ErrUnexpectedEOF
			}
		}
		if i := bytes.IndexByte(w.chunk[pos-w.chunkAt:], '\n'); i >= 0 {
			return pos + int64(i) + 1, nil
		}
		pos = w.chunkAt + int64(len(w.chunk))
	}
}

// load makes the chunk length bytes from at, or as many as the file has.
func (w *recordWindow) load(at, length int64) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.chunk == nil {
		w.chunk = make([]byte, 0, recordChunk)
	}
	w.chunk = w.chunk[:length]
	n, err := w.file.ReadAt(w.chunk, at)
	w.chunk, w.chunkAt = w.chunk[:n], at
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (w *recordWindow) readAt(b []byte, at int64) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	n, err := w.file.ReadAt(b, at)
	if n == len(b) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
