package lanaddr

import (
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeList is a list function whose answer the test sets.
type fakeList struct {
	mu    sync.Mutex
	addrs []Address
	err   error
}

func (f *fakeList) set(addrs []Address, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addrs, f.err = addrs, err
}

func (f *fakeList) list() ([]Address, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addrs, f.err
}

func addr(ip string) Address {
	return Address{IP: netip.MustParseAddr(ip), Interface: "en0", Kind: KindLAN}
}

func TestMonitorAddressesReportsChanges(t *testing.T) {
	f := &fakeList{}
	f.set([]Address{addr("192.168.1.5")}, nil)
	var changes atomic.Int32
	m := newMonitor(f.list, time.Hour, func() { changes.Add(1) })

	steps := []struct {
		name  string
		addrs []Address
		err   error
		want  int32
	}{
		{"first read is not a change", []Address{addr("192.168.1.5")}, nil, 0},
		{"same list", []Address{addr("192.168.1.5")}, nil, 0},
		{"new address", []Address{addr("192.168.1.5"), addr("10.0.0.2")}, nil, 1},
		{"order alone", []Address{addr("10.0.0.2"), addr("192.168.1.5")}, nil, 2},
		{"failed read keeps the last list", nil, errors.New("boom"), 2},
		{"back to the last list", []Address{addr("10.0.0.2"), addr("192.168.1.5")}, nil, 2},
		{"gone", nil, nil, 3},
	}
	for _, s := range steps {
		f.set(s.addrs, s.err)
		_, err := m.Addresses()
		if (err != nil) != (s.err != nil) {
			t.Fatalf("%s: err = %v, want %v", s.name, err, s.err)
		}
		if got := changes.Load(); got != s.want {
			t.Fatalf("%s: %d changes, want %d", s.name, got, s.want)
		}
	}
}

func TestMonitorPollNotifies(t *testing.T) {
	f := &fakeList{}
	f.set([]Address{addr("192.168.1.5")}, nil)
	changed := make(chan struct{}, 1)
	m := newMonitor(f.list, time.Millisecond, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	m.Start()
	defer m.Stop()

	// Record the starting list ourselves, so the change below is
	// a change whether or not the first poll has run yet.
	if _, err := m.Addresses(); err != nil {
		t.Fatal(err)
	}
	f.set([]Address{addr("10.0.0.2")}, nil)
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change notified by polling")
	}
}
