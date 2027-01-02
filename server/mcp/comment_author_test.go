package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/pockode/server/work"
)

// A task reports on its story, a plain chat and an unidentified caller comment
// on it too: each is recorded as what it is, and the task's ID finds its report.
func TestWorkComment_AuthorComesFromTheCaller(t *testing.T) {
	ts := newTestExec(t)
	ctx := context.Background()
	storyID := extractID(t, toolText(callTool(t, ts.exec, "story_create", map[string]string{"title": "S", "agent_role_id": ts.roleID})))
	// Left unstarted, like the story: neither has a session, which is what an
	// unidentified caller must not be matched to.
	callTool(t, ts.exec, "task_create", map[string]string{"story_id": storyID, "title": "Open", "agent_role_id": ts.roleID})
	taskID := extractID(t, toolText(callTool(t, ts.exec, "task_create", map[string]string{"story_id": storyID, "title": "T", "agent_role_id": ts.roleID})))
	if _, err := ts.store.Start(ctx, taskID, "sess-task"); err != nil {
		t.Fatal(err)
	}

	add := func(caller Caller, body string) string {
		t.Helper()
		out, err := callAs(t, ts.exec, caller, "work_comment_add", map[string]any{
			// An author the agent claims for itself is not read.
			"work_id": storyID, "body": body, "notify": false, "author": "user",
		})
		if err != nil {
			t.Fatal(err)
		}
		return extractCommentID(t, out)
	}
	list := func(args map[string]any) []commentItem {
		t.Helper()
		args["work_id"] = storyID
		out, err := callAs(t, ts.exec, Caller{}, "work_comment_list", args)
		if err != nil {
			t.Fatal(err)
		}
		items := []commentItem{}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatal(err)
		}
		return items
	}
	bodies := func(items []commentItem) []string {
		out := []string{}
		for _, c := range items {
			out = append(out, c.Body)
		}
		return out
	}

	reportID := add(Caller{SessionID: "sess-task"}, "report")
	add(Caller{SessionID: "sess-chat"}, "chat note")
	add(Caller{}, "from nowhere")

	all := list(map[string]any{})
	want := []work.Author{work.WorkAuthor(taskID), work.SessionAuthor("sess-chat"), {Kind: work.AuthorUnknown}}
	if len(all) != len(want) {
		t.Fatalf("unfiltered list = %v, want every comment", bodies(all))
	}
	for i, c := range all {
		if c.Author != want[i] {
			t.Errorf("%q is by %+v, want %+v", c.Body, c.Author, want[i])
		}
	}

	for ref, body := range map[string][]string{
		taskID:      {"report"},
		"sess-chat": {"chat note"},
		"unknown":   {"from nowhere"},
		"user":      {},
	} {
		if got := bodies(list(map[string]any{"author": ref})); !slices.Equal(got, body) {
			t.Errorf("author %q lists %v, want %v", ref, got, body)
		}
	}

	if _, err := callAs(t, ts.exec, Caller{SessionID: "sess-chat"}, "work_comment_update", map[string]any{"id": reportID, "body": "rewritten", "notify": false}); err != nil {
		t.Fatal(err)
	}
	got := list(map[string]any{"author": taskID})
	if len(got) != 1 || got[0].Body != "rewritten" || got[0].EditedBy == nil || *got[0].EditedBy != work.SessionAuthor("sess-chat") {
		t.Errorf("after another chat's edit the task's comments = %+v, want its one, marked as edited by the chat", got)
	}
}
