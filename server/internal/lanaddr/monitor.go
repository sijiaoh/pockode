package lanaddr

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// PollInterval is how often a started Monitor re-reads the addresses. No
// standard-library or cross-platform API announces an interface change, and
// listing interfaces is cheap, so a joined Wi-Fi network or a VPN that came up
// reaches subscribers within this long. A reader never waits for it:
// Addresses reads afresh.
const PollInterval = 5 * time.Second

// Monitor keeps this machine's address list current and says when it
// changes, for a server to push to its clients. One per process: the pockode
// server and the cluster each start their own.
type Monitor struct {
	list     func() ([]Address, error)
	interval time.Duration
	onChange func()

	// lastMu guards last and known, and serializes reads.
	lastMu sync.Mutex
	last   []Address
	// known is false until the first successful read: nobody can have been
	// told a list before then, so the first one is not a change.
	known bool

	cancel context.CancelFunc
	done   chan struct{}
}

// NewMonitor returns a Monitor that calls onChange whenever the list differs
// from the one last read — by a poll or by Addresses — including a change of
// order alone, since the first address is the one a client offers first.
// onChange is called from whichever goroutine noticed, without holding any
// lock, and must not block: it is meant to wake a notifier, which then calls
// Addresses for the value (the watch package's latestWatcher is shaped so).
func NewMonitor(onChange func()) *Monitor {
	return newMonitor(List, PollInterval, onChange)
}

func newMonitor(list func() ([]Address, error), interval time.Duration, onChange func()) *Monitor {
	return &Monitor{list: list, interval: interval, onChange: onChange}
}

// Start polls in the background until Stop. Call each once, Start first;
// Addresses needs neither.
func (m *Monitor) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.done = make(chan struct{})
	go m.poll(ctx)
}

func (m *Monitor) Stop() {
	m.cancel()
	<-m.done
}

func (m *Monitor) poll(ctx context.Context) {
	defer close(m.done)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	// Said once when reads start failing and once when they recover, not on
	// every poll: a lasting failure would otherwise write a warning every
	// interval for the life of the process.
	failing := false
	for {
		if _, err := m.Addresses(); err != nil {
			if !failing {
				slog.Warn("failed to read LAN addresses; keeping the last ones until a read succeeds", "error", err)
			}
			failing = true
		} else if failing {
			slog.Info("reading LAN addresses works again")
			failing = false
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Addresses reads the list afresh — a client opening a screen gets what is
// true now, not what the last poll saw — and reports a change it finds the
// same way a poll does. The slice is the caller's.
func (m *Monitor) Addresses() ([]Address, error) {
	// Held across the read, not just the compare: two reads racing could
	// otherwise store the older list last, and report the same change twice.
	m.lastMu.Lock()
	current, err := m.list()
	if err != nil {
		m.lastMu.Unlock()
		return nil, err
	}
	changed := m.known && !slices.Equal(current, m.last)
	m.last = current
	m.known = true
	m.lastMu.Unlock()
	if changed {
		m.onChange()
	}
	return slices.Clone(current), nil
}
