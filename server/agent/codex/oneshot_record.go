package codex

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// This file maps `codex exec --json` onto the records a Codex session writes,
// so a recorded one-shot run (docs/helper-sessions.md) reads in the chat view
// as a session's turn does. exec is not the app-server protocol a session
// speaks — its items are snake_case, carry no turn id and stream no deltas —
// so the session's parser cannot be reused; what each item becomes follows
// handleItemStarted / handleItemCompleted.
//
// Shapes as codex-cli 0.164.0 prints them.

// execItem is an item of an item.* event. Type is what the tool check reads,
// and must decode; the rest stays raw and is read leniently.
type execItem struct {
	ID   string
	Type string
	Raw  json.RawMessage
}

func (i *execItem) UnmarshalJSON(data []byte) error {
	var head struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return err
	}
	i.ID, i.Type, i.Raw = head.ID, head.Type, slices.Clone(data)
	return nil
}

// execRecorder holds what mapping one run's items needs to remember.
type execRecorder struct {
	// reasoningStarted is when each reasoning item still in flight was first
	// seen, for its duration. exec reports no clock of its own.
	reasoningStarted map[string]time.Time
	// plans counts the plan records written, for their ids; lastPlan is the
	// latest, since exec repeats the list unchanged on item.completed.
	plans    int
	lastPlan []agent.PlanStep
}

// item maps one item.* event; kind is the event's type.
func (m *execRecorder) item(log *slog.Logger, kind string, item execItem) []agent.AgentEvent {
	switch item.Type {
	case "agent_message":
		var ev struct {
			Text string `json:"text"`
		}
		if kind != "item.completed" || json.Unmarshal(item.Raw, &ev) != nil || ev.Text == "" {
			return nil
		}
		return []agent.AgentEvent{agent.TextEvent{Content: ev.Text}}

	case "reasoning":
		return m.reasoning(kind, item)

	case "error":
		// Not a failure: the run carries on. exec's name for what app-server
		// sends as a warning or a configWarning.
		var ev struct {
			Message string `json:"message"`
		}
		if kind != "item.completed" || json.Unmarshal(item.Raw, &ev) != nil || ev.Message == "" {
			return nil
		}
		return []agent.AgentEvent{agent.WarningEvent{Message: redactSecrets(ev.Message), Code: "warning"}}

	case "todo_list":
		return m.plan(log, item)

	default:
		// A tool call, which stops the run on the first event that names it:
		// recorded then, so the user sees what the model tried.
		name, input := execToolCall(item)
		return []agent.AgentEvent{agent.ToolCallEvent{ToolName: name, ToolInput: input, ToolUseID: item.ID}}
	}
}

// reasoning records a finished reasoning item as a thinking. Its text is the
// summary, which oneShotArgs asks for as a session does.
func (m *execRecorder) reasoning(kind string, item execItem) []agent.AgentEvent {
	if kind != "item.completed" {
		if _, seen := m.reasoningStarted[item.ID]; !seen {
			if m.reasoningStarted == nil {
				m.reasoningStarted = map[string]time.Time{}
			}
			m.reasoningStarted[item.ID] = time.Now()
		}
		// Says the model is thinking before its text arrives, as
		// handleReasoningStarted does.
		return []agent.AgentEvent{agent.ThinkingDeltaEvent{}}
	}
	var ev struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(item.Raw, &ev)
	var durationMs int64
	if started, ok := m.reasoningStarted[item.ID]; ok {
		delete(m.reasoningStarted, item.ID)
		durationMs = max(time.Since(started).Milliseconds(), 1)
	}
	return []agent.AgentEvent{agent.ThinkingEvent{Content: ev.Text, DurationMs: durationMs}}
}

// plan records the model's checklist. Like turn/plan/updated, each event
// carries the whole list; a list unchanged since the last record is not
// written again.
func (m *execRecorder) plan(log *slog.Logger, item execItem) []agent.AgentEvent {
	var ev struct {
		Items []struct {
			Text      string `json:"text"`
			Completed bool   `json:"completed"`
		} `json:"items"`
	}
	if err := json.Unmarshal(item.Raw, &ev); err != nil {
		log.Warn("failed to parse a todo_list item; the plan update is not recorded", "error", err)
		return nil
	}
	steps := []agent.PlanStep{}
	for _, it := range ev.Items {
		// exec reports done or not; which step is under way it does not say.
		status := agent.PlanStepPending
		if it.Completed {
			status = agent.PlanStepCompleted
		}
		steps = append(steps, agent.PlanStep{Text: it.Text, Status: status})
	}
	if m.plans > 0 && slices.Equal(steps, m.lastPlan) {
		return nil
	}
	m.plans++
	m.lastPlan = steps
	// exec names no turn; the item's id stands in for it in the
	// `<turnId>:plan:<n>` a session's plan carries.
	return []agent.AgentEvent{agent.PlanEvent{Steps: steps, PlanID: fmt.Sprintf("%s:plan:%d", item.ID, m.plans)}}
}

// execToolCall renders a tool item as the call a session records for the same
// tool (toolCallOf). An item it does not know is recorded under its own type
// with the item as its input: the run is stopped on it either way, and the
// user still sees what was tried.
func execToolCall(item execItem) (toolName string, input json.RawMessage) {
	switch item.Type {
	case "command_execution":
		var ev struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(item.Raw, &ev) == nil {
			encoded, _ := json.Marshal(map[string]string{"command": ev.Command})
			return "Bash", encoded
		}
	case "file_change":
		var ev struct {
			Changes json.RawMessage `json:"changes"`
		}
		if json.Unmarshal(item.Raw, &ev) == nil {
			return "Edit", buildEditInput(ev.Changes)
		}
	case "mcp_tool_call":
		var ev struct {
			Server    string          `json:"server"`
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(item.Raw, &ev) == nil {
			args := ev.Arguments
			if len(args) == 0 || string(args) == "null" {
				args = json.RawMessage("{}")
			}
			return ev.Server + ":" + ev.Tool, args
		}
	case "web_search":
		var ev struct {
			Query string `json:"query"`
		}
		if json.Unmarshal(item.Raw, &ev) == nil {
			encoded, _ := json.Marshal(map[string]string{"query": ev.Query})
			return webSearchToolName, encoded
		}
	}
	// An item that names no type, or carries nothing, is stopped as a tool
	// call all the same.
	name, raw := item.Type, item.Raw
	if name == "" {
		name = "unknown"
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	return name, raw
}

// execUsage reads turn.completed's token counts: the run's totals, on the
// convention app-server's thread totals use (input_tokens includes the cached
// ones), so they are normalized the same way. No cost — Codex reports none —
// and no context figures: exec reports neither the window nor the size of the
// last request, and the totals are not a context level (see usageObserver).
func execUsage(log *slog.Logger, line []byte) (session.UsageReport, bool) {
	var event struct {
		Usage struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
			OutputTokens      int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(line, &event); err != nil {
		log.Warn("failed to parse the usage of a one-shot turn; it is not recorded", "error", err)
		return session.UsageReport{}, false
	}
	report := session.UsageReport{Added: codexTokenUsage{
		InputTokens:       event.Usage.InputTokens,
		CachedInputTokens: event.Usage.CachedInputTokens,
		OutputTokens:      event.Usage.OutputTokens,
	}.normalize()}
	return report, !report.IsEmpty()
}
