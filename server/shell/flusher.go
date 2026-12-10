package shell

import (
	"sync"
	"time"
)

// FlushInterval is how often at most a Shell's changes go out to its
// subscribers: a progress bar redrawn a hundred times in it costs one update.
const FlushInterval = 100 * time.Millisecond

// Changes is what changed in a Shell since its last flush.
type Changes struct {
	// Records: at least one record was written. Records are never coalesced;
	// the flag only makes sure a flush happens to send them.
	Records bool
	// Live: the live state changed.
	Live bool
	// OutputRunID and OutputFrom: the running block's lines from OutputFrom
	// on changed. OutputFrom is -1 when no output changed.
	OutputRunID string
	OutputFrom  int
}

// Flusher coalesces one Shell's changes and hands them on at most every
// FlushInterval (docs/shell.md, "Batching and subscribers"). Its owner calls
// the Mark methods — from an Observer, under the Shell's lock — and flush is
// called with that lock held. What each subscriber was sent is flush's to
// track: Changes is the Shell's, and a subscriber that skipped a flush
// merges it into what it still owes.
type Flusher struct {
	lock     sync.Locker
	flush    func(Changes)
	pending  Changes
	timer    *time.Timer
	last     time.Time
	stopped  bool
	interval time.Duration
}

// NewFlusher makes a Flusher that calls flush with lock held.
func NewFlusher(lock sync.Locker, flush func(Changes)) *Flusher {
	return &Flusher{lock: lock, flush: flush, pending: Changes{OutputFrom: -1}, interval: FlushInterval}
}

func (f *Flusher) MarkRecord() {
	f.pending.Records = true
	f.schedule()
}

func (f *Flusher) MarkLive() {
	f.pending.Live = true
	f.schedule()
}

// MarkOutput notes that runID's lines from `from` on changed. A new run
// replaces what an earlier one left: its record, sent first, supersedes it.
func (f *Flusher) MarkOutput(runID string, from int) {
	if f.pending.OutputRunID != runID || f.pending.OutputFrom < 0 || from < f.pending.OutputFrom {
		f.pending.OutputRunID = runID
		f.pending.OutputFrom = from
	}
	f.schedule()
}

// Close flushes what is pending now, with the lock held by the caller, and
// stops: nothing is flushed after it. For a Shell going away, whose last
// records have to reach its subscribers before it is gone.
func (f *Flusher) Close() {
	if f.stopped {
		return
	}
	f.Stop()
	c := f.pending
	f.pending = Changes{OutputFrom: -1}
	if c.Records || c.Live || c.OutputFrom >= 0 {
		f.flush(c)
	}
}

// Stop drops what is pending; nothing is flushed after it.
func (f *Flusher) Stop() {
	f.stopped = true
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
}

func (f *Flusher) schedule() {
	if f.timer != nil || f.stopped {
		return
	}
	// The first change after a quiet spell goes out at once; the ones after
	// it wait for the interval.
	f.timer = time.AfterFunc(max(time.Until(f.last.Add(f.interval)), 0), f.fire)
}

func (f *Flusher) fire() {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.stopped {
		return
	}
	f.timer = nil
	f.last = time.Now()
	c := f.pending
	f.pending = Changes{OutputFrom: -1}
	f.flush(c)
}
