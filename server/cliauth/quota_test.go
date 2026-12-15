package cliauth_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliauth"
	"github.com/pockode/server/cliauth/cliauthtest"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/session"
)

func newQuotaService(t *testing.T, p cliauth.Provider) *cliauth.Service {
	t.Helper()
	s := cliauth.NewService(slog.Default(), cliprofile.NewStore(t.TempDir(), t.TempDir()))
	s.Register(session.AgentTypeClaude, p)
	t.Cleanup(s.Close)
	return s
}

// The client draws windows in the order given: all-models from shortest to
// longest, then the scoped ones.
func TestQuota_OrdersWindows(t *testing.T) {
	s := newQuotaService(t, cliauthtest.New(cliauthtest.State{Quota: cliauth.Quota{
		State: cliauth.QuotaOK,
		Windows: []cliauth.QuotaWindow{
			{DurationMins: 10080, Scope: "Opus"},
			{DurationMins: 10080},
			{DurationMins: 300, Scope: "Sonnet"},
			{DurationMins: 300},
		},
	}}))

	got, err := s.Quota(context.Background(), session.AgentTypeClaude, cliprofile.SelectCurrent())
	if err != nil {
		t.Fatalf("Quota: %v", err)
	}
	want := []cliauth.QuotaWindow{
		{DurationMins: 300},
		{DurationMins: 10080},
		{DurationMins: 300, Scope: "Sonnet"},
		{DurationMins: 10080, Scope: "Opus"},
	}
	if got.State != cliauth.QuotaOK || !slices.EqualFunc(got.Windows, want, func(a, b cliauth.QuotaWindow) bool {
		return a.DurationMins == b.DurationMins && a.Scope == b.Scope
	}) {
		t.Errorf("got %+v, want windows %+v", got, want)
	}
}

// noQuotaProvider is a CLI whose integration cannot read its limits.
type noQuotaProvider struct{ cliauth.Provider }

// A read that went wrong is an answer, never an error and never a state that
// reads as "no limits".
func TestQuota_FailuresAreUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider cliauth.Provider
		want     string
	}{
		{"read failed", cliauthtest.New(cliauthtest.State{QuotaErr: errors.New("claude get_usage did not finish in time (limit 15s)")}), "did not finish in time"},
		{"not installed", cliauthtest.New(cliauthtest.State{QuotaErr: &agent.BinaryNotFoundError{Name: "claude"}}), "claude CLI not found"},
		{"no reader", noQuotaProvider{cliauthtest.New(cliauthtest.State{})}, "cannot read claude's plan usage limits yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newQuotaService(t, tc.provider)
			got, err := s.Quota(context.Background(), session.AgentTypeClaude, cliprofile.SelectCurrent())
			if err != nil {
				t.Fatalf("Quota: %v", err)
			}
			if got.State != cliauth.QuotaUnavailable || len(got.Windows) != 0 || !strings.Contains(got.Error, tc.want) {
				t.Errorf("got %+v, want unavailable containing %q", got, tc.want)
			}
		})
	}
}

func TestQuota_RefusedRequests(t *testing.T) {
	s := newQuotaService(t, cliauthtest.New(cliauthtest.State{}))

	if _, err := s.Quota(context.Background(), "gemini", cliprofile.SelectCurrent()); !errors.Is(err, cliauth.ErrUnknownAgent) {
		t.Errorf("unknown agent: got %v, want ErrUnknownAgent", err)
	}
	if _, err := s.Quota(context.Background(), session.AgentTypeClaude, cliprofile.Select("no-such-profile")); !errors.Is(err, cliprofile.ErrNotFound) {
		t.Errorf("unknown profile: got %v, want cliprofile.ErrNotFound", err)
	}
}

// Starting the CLI may refresh its token and write the credentials back, so a
// quota read takes its turn with the profile's other commands.
func TestQuota_WaitsForTheProfilesLock(t *testing.T) {
	p := blockingProvider{
		Provider: cliauthtest.New(cliauthtest.State{Quota: cliauth.Quota{State: cliauth.QuotaNotApplicable}}),
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	s := newQuotaService(t, p)

	go func() { _, _ = s.Statuses(context.Background(), session.AgentTypeClaude, cliprofile.SelectCurrent()) }()
	<-p.entered

	done := make(chan cliauth.Quota)
	go func() {
		q, _ := s.Quota(context.Background(), session.AgentTypeClaude, cliprofile.SelectCurrent())
		done <- q
	}()
	select {
	case q := <-done:
		t.Fatalf("quota read did not wait for the status read: %+v", q)
	case <-time.After(100 * time.Millisecond):
	}

	close(p.release)
	if q := <-done; q.State != cliauth.QuotaNotApplicable {
		t.Errorf("got %+v, want not_applicable", q)
	}
}
