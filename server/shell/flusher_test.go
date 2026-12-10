package shell

import (
	"sync"
	"testing"
	"time"
)

func TestFlusherCoalesces(t *testing.T) {
	var lock sync.Mutex
	flushed := make(chan Changes, 10)
	f := NewFlusher(&lock, func(c Changes) { flushed <- c })

	lock.Lock()
	f.MarkOutput("r1", 5)
	lock.Unlock()
	// The first change after a quiet spell goes out at once.
	select {
	case c := <-flushed:
		if c.OutputRunID != "r1" || c.OutputFrom != 5 || c.Live || c.Records {
			t.Fatalf("first flush %+v", c)
		}
	case <-time.After(FlushInterval / 2):
		t.Fatal("the first change waited for the interval")
	}

	start := time.Now()
	lock.Lock()
	f.MarkOutput("r1", 7)
	f.MarkOutput("r1", 3)
	f.MarkOutput("r1", 9)
	f.MarkLive()
	f.MarkRecord()
	lock.Unlock()
	c := <-flushed
	if time.Since(start) < FlushInterval/2 {
		t.Fatal("a second flush came before the interval")
	}
	if c.OutputFrom != 3 || !c.Live || !c.Records {
		t.Fatalf("coalesced flush %+v", c)
	}

	// A new run replaces the output an earlier one left.
	lock.Lock()
	f.MarkOutput("r1", 0)
	f.MarkOutput("r2", 4)
	lock.Unlock()
	if c := <-flushed; c.OutputRunID != "r2" || c.OutputFrom != 4 {
		t.Fatalf("new run %+v", c)
	}

	lock.Lock()
	f.MarkLive()
	f.Stop()
	lock.Unlock()
	select {
	case c := <-flushed:
		t.Fatalf("flushed after Stop: %+v", c)
	case <-time.After(2 * FlushInterval):
	}
}
