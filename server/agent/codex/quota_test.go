package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/cliauth"
)

// The answers the fake app-server gives account/rateLimits/read.
const (
	fakeRateLimitsResult      = `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":1797364547},"secondary":null,"rateLimitReachedType":null},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":1797364547},"secondary":null,"rateLimitReachedType":null}}}`
	fakeRateLimitsEmptyResult = `{"rateLimits":{"limitId":"codex","primary":null,"secondary":null,"rateLimitReachedType":null},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":null,"secondary":null,"rateLimitReachedType":null}}}`
)

func unix(s int64) *time.Time {
	t := time.Unix(s, 0).UTC()
	return &t
}

// TestParseRateLimits_Recorded reads account/rateLimits/read's answer as
// codex-cli 0.172.0 gave it for a Plus account (the account id and the reset
// credit's id replaced): both windows at 0%, which are reported, not absent;
// a zero credit balance, which is not shown.
func TestParseRateLimits_Recorded(t *testing.T) {
	b, err := os.ReadFile("testdata/rate_limits_read_0.172.0.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseRateLimits(slog.Default(), b)
	if err != nil {
		t.Fatalf("parseRateLimits: %v", err)
	}
	want := cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
		{DurationMins: 300, UsedPercent: 0, ResetsAt: unix(1797364547)},
		{DurationMins: 10080, UsedPercent: 0, ResetsAt: unix(1797951347)},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The cases below follow the schema codex-cli 0.172.0 generates
// (`codex app-server generate-ts --experimental`).
func TestParseRateLimits(t *testing.T) {
	const reset = 1797364547
	tests := []struct {
		name   string
		result string
		want   cliauth.Quota
	}{
		{
			// Windows go by their duration: a weekly window in primary is a
			// weekly window.
			name:   "classified by duration, not by slot",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":40,"windowDurationMins":10080,"resetsAt":1797364547},"secondary":{"usedPercent":5,"windowDurationMins":300,"resetsAt":null}}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 10080, UsedPercent: 40, ResetsAt: unix(reset)},
				{DurationMins: 300, UsedPercent: 5},
			}},
		},
		{
			name: "a model's own limits are scoped to it, after the default ones",
			result: `{"rateLimitsByLimitId":{
				"codex_bengalfox":{"limitName":"GPT-5.3-Codex-Spark","primary":{"usedPercent":81,"windowDurationMins":10080,"resetsAt":null},"secondary":null},
				"codex_other":{"limitName":null,"normalModelSlug":"gpt-5.5","primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null}},
				"codex_bare":{"primary":{"usedPercent":2,"windowDurationMins":300,"resetsAt":null}},
				"codex":{"primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":null},"secondary":null}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 12},
				{DurationMins: 300, Scope: "codex_bare", UsedPercent: 2},
				{DurationMins: 10080, Scope: "GPT-5.3-Codex-Spark", UsedPercent: 81},
				{DurationMins: 300, Scope: "gpt-5.5", UsedPercent: 1},
			}},
		},
		{
			// Codex says the snapshot is reached; the fullest window is the one.
			name:   "rateLimitReachedType marks the fullest window",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":63,"windowDurationMins":300,"resetsAt":null},"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"rate_limit_reached"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 63},
				{DurationMins: 10080, UsedPercent: 100, Reached: true},
			}},
		},
		{
			// A workspace stop is the account's, not a window's: the windows keep
			// their real figures and none is reached.
			name:   "a workspace limit marks no window",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":30,"windowDurationMins":300,"resetsAt":null},"secondary":{"usedPercent":8,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"workspace_member_credits_depleted"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 30},
				{DurationMins: 10080, UsedPercent: 8},
			}, WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceMember}},
		},
		{
			name:   "a workspace limit on a model's snapshot is the account's",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":30,"windowDurationMins":300,"resetsAt":null}},"spark":{"limitName":"Spark","primary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"workspace_owner_usage_limit_reached"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 30},
				{DurationMins: 10080, Scope: "Spark", UsedPercent: 100},
			}, WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceUsage, Role: cliauth.QuotaWorkspaceOwner}},
		},
		{
			// The default snapshot's wins over another's, whatever the keys.
			name:   "the default snapshot's workspace limit is taken",
			result: `{"rateLimitsByLimitId":{"a_model":{"primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null},"rateLimitReachedType":"workspace_member_usage_limit_reached"},"codex":{"primary":{"usedPercent":2,"windowDurationMins":300,"resetsAt":null},"rateLimitReachedType":"workspace_owner_credits_depleted"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 2},
				{DurationMins: 300, Scope: "a_model", UsedPercent: 1},
			}, WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceOwner}},
		},
		{
			name:   "else the first by key",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":2,"windowDurationMins":300,"resetsAt":null}},"b_model":{"primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null},"rateLimitReachedType":"workspace_owner_credits_depleted"},"a_model":{"primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null},"rateLimitReachedType":"workspace_member_usage_limit_reached"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 2},
				{DurationMins: 300, Scope: "a_model", UsedPercent: 1},
				{DurationMins: 300, Scope: "b_model", UsedPercent: 1},
			}, WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceUsage, Role: cliauth.QuotaWorkspaceMember}},
		},
		{
			// One snapshot's workspace stop does not hide another's used-up window.
			name:   "a workspace limit beside a reached window",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":30,"windowDurationMins":300,"resetsAt":null},"rateLimitReachedType":"workspace_owner_credits_depleted"},"spark":{"limitName":"Spark","primary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"rate_limit_reached"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 30},
				{DurationMins: 10080, Scope: "Spark", UsedPercent: 100, Reached: true},
			}, WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceOwner}},
		},
		{
			// Codex said what stops the account; that is not an empty answer.
			name:   "a workspace limit with no window to draw",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":null,"secondary":null,"rateLimitReachedType":"workspace_owner_credits_depleted"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{},
				WorkspaceLimit: &cliauth.QuotaWorkspaceLimit{Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceOwner}},
		},
		{
			// A reason this server does not know still says the account is
			// stopped, so it is read as a used-up window rather than dropped.
			name:   "an unknown rateLimitReachedType marks the fullest window",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":null},"secondary":{"usedPercent":10,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"some_new_reason"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 40, Reached: true},
				{DurationMins: 10080, UsedPercent: 10},
			}},
		},
		{
			// Without Codex's word, 100% is shown as 100% and nothing more.
			name:   "100% without rateLimitReachedType is not reached",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":null},"secondary":null,"rateLimitReachedType":null}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 100},
			}},
		},
		{
			name:   "only the reached snapshot's windows are marked",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":90,"windowDurationMins":300,"resetsAt":null}},"spark":{"limitName":"Spark","primary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":null},"rateLimitReachedType":"rate_limit_reached"}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 90},
				{DurationMins: 10080, Scope: "Spark", UsedPercent: 100, Reached: true},
			}},
		},
		{
			name:   "more than 100 is not clamped",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":104.5,"windowDurationMins":300,"resetsAt":null}}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 104.5},
			}},
		},
		{
			name:   "a window without a duration is left out",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":3,"windowDurationMins":null,"resetsAt":null},"secondary":{"usedPercent":7,"windowDurationMins":10080,"resetsAt":null}}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 10080, UsedPercent: 7},
			}},
		},
		{
			// Older versions answer with the single-bucket view alone.
			name:   "no rateLimitsByLimitId",
			result: `{"rateLimits":{"primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":null},"secondary":null,"credits":{"hasCredits":true,"unlimited":false,"balance":"120"}},"rateLimitsByLimitId":null}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 12},
			}, Credits: &cliauth.QuotaCredits{Balance: "120"}},
		},
		{
			name:   "unlimited credits",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null},"credits":{"hasCredits":true,"unlimited":true,"balance":null}}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 1},
			}, Credits: &cliauth.QuotaCredits{Unlimited: true}},
		},
		{
			name:   "an unreadable balance is not shown",
			result: `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":1,"windowDurationMins":300,"resetsAt":null},"credits":{"hasCredits":true,"unlimited":false,"balance":"lots"}}}}`,
			want: cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 1},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseRateLimits(slog.Default(), json.RawMessage(tt.result))
			if err != nil {
				t.Fatalf("parseRateLimits: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// No failure becomes a 0% window, an empty ok or not_applicable: each is an
// error, which the Service turns into unavailable.
func TestParseRateLimits_Failures(t *testing.T) {
	tests := []struct {
		name    string
		result  string
		wantErr error
	}{
		{"empty snapshot", fakeRateLimitsEmptyResult, errNoRateLimits},
		{"every snapshot empty", `{"rateLimitsByLimitId":{"codex":{"primary":null,"secondary":null},"spark":{"primary":null,"secondary":null}}}`, errNoRateLimits},
		{"no snapshot at all", `{"rateLimits":null,"rateLimitsByLimitId":null}`, errRateLimitsShape},
		{"no window has a duration", `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":3,"windowDurationMins":null}}}}`, errRateLimitsShape},
		{"no usedPercent", `{"rateLimitsByLimitId":{"codex":{"primary":{"windowDurationMins":300}}}}`, errRateLimitsShape},
		{"wrong type", `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":"12%","windowDurationMins":300}}}}`, errRateLimitsShape},
		{"not an object", `[]`, errRateLimitsShape},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseRateLimits(slog.Default(), json.RawMessage(tt.result))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("got %+v, %v; want %v", got, err, tt.wantErr)
			}
		})
	}
}

// noRetryDelay keeps the tests from sitting through the pause before a retry.
func noRetryDelay(t *testing.T) {
	t.Helper()
	saved := quotaRetryDelay
	quotaRetryDelay = 0
	t.Cleanup(func() { quotaRetryDelay = saved })
}

func TestAuth_Quota(t *testing.T) {
	noRetryDelay(t)
	tests := []struct {
		name string
		role string
	}{
		{"read", fakeSignedIn},
		// The first answer is empty; the second, on the same app-server, is not.
		{"empty answer retried once", fakeRateLimitsEmptyOnce},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fakeCodexAuth(t, tt.role).Quota(context.Background(), "")
			if err != nil {
				t.Fatalf("Quota: %v", err)
			}
			want := cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{
				{DurationMins: 300, UsedPercent: 12, ResetsAt: unix(1797364547)},
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestAuth_QuotaFailures(t *testing.T) {
	noRetryDelay(t)
	tests := []struct {
		name    string
		role    string
		wantMsg string
	}{
		{"still empty after the retry", fakeRateLimitsEmpty, "no usage limit windows"},
		{"method not found", fakeTooOld, "update codex"},
		// What Codex actually answers a method it does not know.
		{"unknown variant", fakeUnknownMethod, "update codex"},
		{"app-server exits", fakeExits, "failed to load config.toml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fakeCodexAuth(t, tt.role).Quota(context.Background(), "")
			if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("got %+v, %v; want an error containing %q", got, err, tt.wantMsg)
			}
		})
	}
}
