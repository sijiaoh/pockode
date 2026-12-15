package claude

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliauth"
)

// recordedUsage is get_usage's answer as Claude Code 2.1.346 printed it, for a
// Max account: five_hour null, the codename fields around limits[], one weekly
// all-models row and one weekly row scoped to a model.
func recordedUsage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/get_usage_2.1.346.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(b), `"request_id":"u1"`, `"request_id":"`+quotaUsageRequestID+`"`, 1)
}

// usageFrame wraps a get_usage answer body in its control_response.
func usageFrame(subtype, body string) string {
	return `{"type":"control_response","response":{"subtype":"` + subtype + `","request_id":"` + quotaUsageRequestID + `","response":` + body + `}}`
}

func readUsage(lines ...string) (cliauth.Quota, error) {
	r := usageReader{log: slog.Default()}
	for _, l := range lines {
		_ = r.line([]byte(l))
	}
	return r.result(agent.RunResult{Stderr: "fake stderr reason\n", ExitCode: 1})
}

func TestReadUsage_Recorded(t *testing.T) {
	initialize := `{"type":"control_response","response":{"subtype":"success","request_id":"` + quotaInitializeRequestID + `","response":{"commands":[]}}}`

	got, err := readUsage(initialize, recordedUsage(t))
	if err != nil {
		t.Fatalf("readUsage: %v", err)
	}
	resets := func(s string) *time.Time {
		tm, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return &tm
	}
	want := []cliauth.QuotaWindow{
		{DurationMins: 10080, UsedPercent: 48.1, ResetsAt: resets("2026-12-19T11:00:00.228611Z")},
		{DurationMins: 10080, Scope: "Fable", UsedPercent: 0, ResetsAt: resets("2026-12-19T11:00:00Z")},
	}
	if got.State != cliauth.QuotaOK || len(got.Windows) != len(want) {
		t.Fatalf("got %+v, want ok with %d windows", got, len(want))
	}
	for i, w := range want {
		g := got.Windows[i]
		if g.DurationMins != w.DurationMins || g.Scope != w.Scope || g.UsedPercent != w.UsedPercent || g.Reached || !g.ResetsAt.Equal(*w.ResetsAt) {
			t.Errorf("window %d: got %+v, want %+v", i, g, w)
		}
	}
}

func TestParseUsage_Windows(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits string
		want   []cliauth.QuotaWindow
	}{
		{
			// Accounts already cut off have been reported at 99.x precise:
			// reached goes by the whole percentage.
			name:   "reached by the whole percentage",
			limits: `[{"kind":"weekly_all","group":"weekly","percent":100,"percent_precise":99.6,"resets_at":"2026-12-19T11:00:00Z","scope":null}]`,
			want:   []cliauth.QuotaWindow{{DurationMins: 10080, UsedPercent: 99.6, Reached: true}},
		},
		{
			name:   "over 100 is not clamped",
			limits: `[{"group":"weekly","percent":104,"percent_precise":103.5,"scope":null}]`,
			want:   []cliauth.QuotaWindow{{DurationMins: 10080, UsedPercent: 103.5, Reached: true}},
		},
		{
			name:   "the session group is the 5-hour window",
			limits: `[{"kind":"session","group":"session","percent":12,"percent_precise":11.5,"scope":null}]`,
			want:   []cliauth.QuotaWindow{{DurationMins: 300, UsedPercent: 11.5}},
		},
		{
			// Neither guessed at nor a failure of the read.
			name:   "unknown group and non-model scope are left out",
			limits: `[{"group":"monthly","percent":5,"percent_precise":5},{"group":"weekly","percent":5,"percent_precise":5,"scope":{"model":null,"surface":{"display_name":"Cowork"}}},{"group":"weekly","percent":3,"percent_precise":3,"scope":null}]`,
			want:   []cliauth.QuotaWindow{{DurationMins: 10080, UsedPercent: 3}},
		},
		{
			name:   "no limits is ok and empty",
			limits: `[]`,
			want:   nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUsageResponse(slog.Default(), []byte(usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"five_hour":null,"limits":`+tc.limits+`}}`)))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if got.State != cliauth.QuotaOK || len(got.Windows) != len(tc.want) {
				t.Fatalf("got %+v, want ok with %+v", got, tc.want)
			}
			for i, w := range tc.want {
				g := got.Windows[i]
				if g.DurationMins != w.DurationMins || g.Scope != w.Scope || g.UsedPercent != w.UsedPercent || g.Reached != w.Reached {
					t.Errorf("window %d: got %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

// API keys, Bedrock and Vertex have no plan limits. The answer is 2.1.346's,
// recorded with ANTHROPIC_API_KEY set.
func TestParseUsage_NotApplicable(t *testing.T) {
	got, err := parseUsageResponse(slog.Default(), []byte(usageFrame("success", `{"session":{"total_cost_usd":0,"total_api_duration_ms":0,"total_duration_ms":2204,"total_lines_added":0,"total_lines_removed":0,"model_usage":{}},"subscription_type":null,"rate_limits_available":false,"rate_limits":null,"behaviors":null}`)))
	if err != nil || got.State != cliauth.QuotaNotApplicable {
		t.Errorf("got %+v, %v; want not_applicable", got, err)
	}
}

// Every failure is an error — "unavailable" — and never 0% or
// not_applicable.
func TestReadUsage_Failures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{
			name:  "rate limits available but null",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":null}`)},
			want:  "could not fetch its plan usage limits",
		},
		{
			name:  "unknown response subtype",
			lines: []string{usageFrame("partial", `{"rate_limits_available":true}`)},
			want:  `subtype Pockode does not know ("partial")`,
		},
		{
			name:  "get_usage not supported",
			lines: []string{`{"type":"control_response","response":{"subtype":"error","request_id":"` + quotaUsageRequestID + `","error":"Unsupported control request subtype: get_usage","error_code":"unsupported_request"}}`},
			want:  "claude refused get_usage: Unsupported control request subtype: get_usage",
		},
		{
			name:  "no rate_limits_available",
			lines: []string{usageFrame("success", `{"rate_limits":{"limits":[]}}`)},
			want:  "no rate_limits_available",
		},
		{
			name:  "no limits",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"seven_day":{"utilization":49}}}`)},
			want:  "no rate_limits.limits",
		},
		{
			// Limits the CLI reported are not "none reported" because
			// Pockode can place none of them.
			name:  "no limit Pockode can place",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"limits":[{"group":"monthly","percent":5,"percent_precise":5}]}}`)},
			want:  "none of its 1 limits is one Pockode can place",
		},
		{
			name:  "limit without its percentage",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"limits":[{"group":"weekly","percent":49,"scope":null}]}}`)},
			want:  "limit 0 has no percent",
		},
		{
			name:  "wrong type",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"limits":[{"group":"weekly","percent":"49"}]}}`)},
			want:  "does not have the shape Pockode reads",
		},
		{
			name:  "unreadable reset time",
			lines: []string{usageFrame("success", `{"rate_limits_available":true,"rate_limits":{"limits":[{"group":"weekly","percent":1,"percent_precise":1,"resets_at":"Monday"}]}}`)},
			want:  "limit 0 resets_at",
		},
		{
			name:  "exited without answering",
			lines: []string{`{"type":"control_response","response":{"subtype":"success","request_id":"` + quotaInitializeRequestID + `","response":{}}}`, "not json"},
			want:  "claude exited without answering get_usage: fake stderr reason",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readUsage(tc.lines...)
			if err == nil {
				t.Fatalf("got %+v, want an error", got)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, want it to contain %q", err, tc.want)
			}
		})
	}
}
