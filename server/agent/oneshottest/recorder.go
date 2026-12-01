// Package oneshottest records what an agent.OneShotRunner hands its recorder,
// for the runners' tests.
package oneshottest

import (
	"context"
	"sync"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// Recorder is an agent.OneShotRecorder that keeps everything it is handed, and
// is its own recording. Read its fields once the run has returned.
type Recorder struct {
	// StartErr, when set, is what StartRecording fails with.
	StartErr error
	// OnRecord, when set, is called with each event after it is kept.
	OnRecord func(agent.AgentEvent)

	recordMu sync.Mutex
	Started  []agent.OneShotRun
	Events   []agent.AgentEvent
	Usage    []session.UsageReport
	Ends     []error
}

func (r *Recorder) StartRecording(_ context.Context, run agent.OneShotRun) (agent.OneShotRecording, error) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	r.Started = append(r.Started, run)
	if r.StartErr != nil {
		return nil, r.StartErr
	}
	return r, nil
}

func (r *Recorder) Record(event agent.AgentEvent) {
	r.recordMu.Lock()
	r.Events = append(r.Events, event)
	r.recordMu.Unlock()
	if r.OnRecord != nil {
		r.OnRecord(event)
	}
}

func (r *Recorder) AddUsage(report session.UsageReport) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	r.Usage = append(r.Usage, report)
}

func (r *Recorder) End(runErr error) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	r.Ends = append(r.Ends, runErr)
}
