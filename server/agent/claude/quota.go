package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliauth"
)

// quotaTimeout bounds the plan usage read. It took about 2s on Claude Code
// 2.1.346 (no model call), so 15s — the status read's budget — only has to
// outlast a contended machine.
const quotaTimeout = 15 * time.Second

// quotaArgs start Claude Code as an SDK host would, to answer control requests
// and nothing else: no prompt is sent, so no turn runs.
//   - --verbose is required by --print with stream-json output.
//   - --no-session-persistence keeps the read from leaving a session behind.
//   - --strict-mcp-config with no --mcp-config keeps the user's and the
//     project's MCP servers from being started for a read that uses none.
var quotaArgs = []string{
	"--print",
	"--input-format", "stream-json",
	"--output-format", "stream-json",
	"--verbose",
	"--strict-mcp-config",
	"--no-session-persistence",
}

const (
	quotaInitializeRequestID = "pockode-initialize"
	quotaUsageRequestID      = "pockode-get-usage"
)

// quotaInput is the whole of what the CLI is handed. stdin is closed after it,
// and the CLI answers both requests before it exits on that: the read ends
// with the CLI's own exit rather than a kill, which could land while it writes
// back a refreshed OAuth token. skip_behaviors leaves the answer's `behaviors`
// out (null), which Pockode does not read.
//
// TODO: Follow get_usage to its stable name once it leaves experimental — the
// SDK calls the method usage_EXPERIMENTAL_MAY_CHANGE_DO_NOT_RELY_ON_THIS_API_YET.
// Until then every surprise in its answer is an error here, which the Service
// turns into "unavailable": one line per account row, never the row itself.
const quotaInput = `{"type":"control_request","request_id":"` + quotaInitializeRequestID + `","request":{"subtype":"initialize"}}
{"type":"control_request","request_id":"` + quotaUsageRequestID + `","request":{"subtype":"get_usage","skip_behaviors":true}}
`

var _ cliauth.QuotaReader = (*Auth)(nil)

// Quota implements cliauth.QuotaReader through the get_usage control request.
// See docs/cli-quota-ui.md#claude.
func (a *Auth) Quota(ctx context.Context, profileID string) (cliauth.Quota, error) {
	profile, err := a.launch(profileID)
	if err != nil {
		return cliauth.Quota{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, quotaTimeout)
	defer cancel()

	r := usageReader{log: a.log}
	res, err := agent.RunStream(ctx, a.log, a.binary, a.workDir, profile.Env, quotaArgs, quotaInput, nil, r.line)
	if err != nil {
		return cliauth.Quota{}, cliauth.TimeoutError(ctx, err, "claude get_usage", quotaTimeout)
	}
	return r.result(res)
}

// usageReader picks get_usage's answer out of the CLI's output. Every other
// line — initialize's answer, anything a later version prints besides — is
// passed over.
type usageReader struct {
	log    *slog.Logger
	answer []byte
}

func (r *usageReader) line(line []byte) error {
	if r.answer != nil {
		return nil
	}
	var frame struct {
		Type     string `json:"type"`
		Response struct {
			RequestID string `json:"request_id"`
		} `json:"response"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return nil
	}
	if frame.Type == "control_response" && frame.Response.RequestID == quotaUsageRequestID {
		r.answer = append([]byte(nil), line...)
	}
	return nil
}

func (r *usageReader) result(res agent.RunResult) (cliauth.Quota, error) {
	if r.answer == nil {
		// Only stderr is quoted: what Claude prints on stdout here carries the
		// account's details, and the reason is logged.
		return cliauth.Quota{}, fmt.Errorf("claude exited without answering get_usage: %s", statusFailureReason(res))
	}
	return parseUsageResponse(r.log, r.answer)
}

// usageGroupDurations maps a limit's group to its window's length in minutes.
//
// "weekly" is measured. "session" is the 5-hour window under the name Claude
// Code 2.1.346's own schema gives its group ("The server's row group, e.g.
// 'session' or 'weekly'") and its kind ('session', 'weekly_all',
// 'weekly_scoped').
//
// TODO: Check "session" against a real answer. get_usage on 2.1.325–2.1.346
// returns no 5-hour row (five_hour is null and limits[] holds weekly rows
// only), so only the weekly windows show until a version returns it again; if
// it comes back under another group, map that instead.
var usageGroupDurations = map[string]int{
	"session": 300,
	"weekly":  10080,
}

// usageResponse is the control_response to get_usage.
type usageResponse struct {
	Type     string `json:"type"`
	Response struct {
		Subtype  string          `json:"subtype"`
		Error    string          `json:"error"`
		Response json.RawMessage `json:"response"`
	} `json:"response"`
}

// usageAnswer is what get_usage answers with. Only rate_limits.limits[] is
// read: every other field in rate_limits is an internal codename (five_hour,
// seven_day_omelette, tangelo, ...), and reading none of them means a renamed
// or removed one changes nothing. The fields the state is decided by are
// pointers or raw, so a missing field is told apart from false and null.
type usageAnswer struct {
	RateLimitsAvailable *bool           `json:"rate_limits_available"`
	RateLimits          json.RawMessage `json:"rate_limits"`
}

type usageRateLimits struct {
	Limits *[]usageLimit `json:"limits"`
}

type usageLimit struct {
	Group string `json:"group"`
	// Percent is the CLI's whole percentage, and the one reached is decided
	// by: accounts already cut off have been reported with PercentPrecise stuck
	// at 99.x.
	Percent        *float64 `json:"percent"`
	PercentPrecise *float64 `json:"percent_precise"`
	ResetsAt       string   `json:"resets_at"`
	Scope          *struct {
		Model *struct {
			DisplayName string `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
}

// errUsageShape is an answer that does not have the shape Pockode reads.
var errUsageShape = errors.New("claude's get_usage answer does not have the shape Pockode reads; this Claude Code version may report its usage limits differently")

// parseUsageResponse turns get_usage's answer into a Quota. Every failure is an
// error — the Service's "unavailable" — and never an empty QuotaOK or
// QuotaNotApplicable, which would read as limits untouched.
//
// A limit whose group or scope Pockode does not know is left out and logged,
// not drawn under a guessed duration or as an all-models window, and not a
// failure of the whole read — unless it leaves nothing: limits the CLI did
// report, none of which can be drawn, are not "no limits reported".
func parseUsageResponse(log *slog.Logger, line []byte) (cliauth.Quota, error) {
	var resp usageResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return cliauth.Quota{}, fmt.Errorf("%w: %v", errUsageShape, err)
	}
	switch resp.Response.Subtype {
	case "success":
	case "error":
		return cliauth.Quota{}, fmt.Errorf("claude refused get_usage: %s", resp.Response.Error)
	default:
		return cliauth.Quota{}, fmt.Errorf("claude answered get_usage with a response subtype Pockode does not know (%q)", resp.Response.Subtype)
	}

	var answer usageAnswer
	if err := json.Unmarshal(resp.Response.Response, &answer); err != nil {
		return cliauth.Quota{}, fmt.Errorf("%w: %v", errUsageShape, err)
	}
	if answer.RateLimitsAvailable == nil {
		return cliauth.Quota{}, fmt.Errorf("%w: no rate_limits_available", errUsageShape)
	}
	if !*answer.RateLimitsAvailable {
		return cliauth.Quota{State: cliauth.QuotaNotApplicable}, nil
	}
	if len(answer.RateLimits) == 0 || string(answer.RateLimits) == "null" {
		return cliauth.Quota{}, errors.New("claude could not fetch its plan usage limits: it reported rate_limits as null")
	}

	var limits usageRateLimits
	if err := json.Unmarshal(answer.RateLimits, &limits); err != nil {
		return cliauth.Quota{}, fmt.Errorf("%w: %v", errUsageShape, err)
	}
	if limits.Limits == nil {
		return cliauth.Quota{}, fmt.Errorf("%w: no rate_limits.limits", errUsageShape)
	}

	windows := []cliauth.QuotaWindow{}
	for i, l := range *limits.Limits {
		duration, ok := usageGroupDurations[l.Group]
		if !ok {
			log.Warn("skipping a Claude usage limit in a group Pockode does not know", "group", l.Group, "index", i)
			continue
		}
		var scope string
		if l.Scope != nil {
			if l.Scope.Model == nil || l.Scope.Model.DisplayName == "" {
				log.Warn("skipping a Claude usage limit scoped to something other than a model", "group", l.Group, "index", i)
				continue
			}
			scope = l.Scope.Model.DisplayName
		}
		if l.Percent == nil || l.PercentPrecise == nil {
			return cliauth.Quota{}, fmt.Errorf("%w: limit %d has no percent", errUsageShape, i)
		}
		w := cliauth.QuotaWindow{
			DurationMins: duration,
			Scope:        scope,
			UsedPercent:  *l.PercentPrecise,
			Reached:      *l.Percent >= 100,
		}
		if l.ResetsAt != "" {
			t, err := time.Parse(time.RFC3339Nano, l.ResetsAt)
			if err != nil {
				return cliauth.Quota{}, fmt.Errorf("%w: limit %d resets_at: %v", errUsageShape, i, err)
			}
			w.ResetsAt = &t
		}
		windows = append(windows, w)
	}
	if len(windows) == 0 && len(*limits.Limits) > 0 {
		return cliauth.Quota{}, fmt.Errorf("%w: none of its %d limits is one Pockode can place", errUsageShape, len(*limits.Limits))
	}
	return cliauth.Quota{State: cliauth.QuotaOK, Windows: windows}, nil
}
