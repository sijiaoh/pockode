package work

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// testAuthor is who writes a comment in tests that are not about authors.
var testAuthor = SessionAuthor("test-author")

func bodiesOf(comments []Comment) []string {
	out := []string{}
	for _, c := range comments {
		out = append(out, c.Body)
	}
	return out
}

func TestCommentAuthor_EveryKindSurvivesAReloadAndNarrowsTheList(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	story := createStory(t, s, "S")
	authors := map[string]Author{
		"task-1":  WorkAuthor("task-1"),
		"sess-1":  SessionAuthor("sess-1"),
		"user":    {Kind: AuthorUser},
		"pockode": {Kind: AuthorPockode},
		"unknown": {Kind: AuthorUnknown},
	}
	for ref, author := range authors {
		if _, err := s.AddComment(ctx, story.ID, author, ref, false); err != nil {
			t.Fatal(err)
		}
	}

	s, err = NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	comments, err := s.ListComments(story.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != len(authors) {
		t.Fatalf("got %d comments, want %d", len(comments), len(authors))
	}
	for ref, author := range authors {
		got := CommentsBy(comments, ref)
		if len(got) != 1 || got[0].Body != ref || got[0].Author != author {
			t.Errorf("CommentsBy(%q) = %+v, want the one by %+v", ref, got, author)
		}
	}
}

func TestCommentAuthor_CommentsStoredWithoutOneAreUnknown(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "works"), 0755); err != nil {
		t.Fatal(err)
	}
	old := `{"works":[{"id":"s1","title":"S","status":"closed"}],
		"comments":[{"id":"c1","work_id":"s1","body":"Task t1 is done","created_at":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, "works", "index.json"), []byte(old), 0644); err != nil {
		t.Fatal(err)
	}

	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	comments, _ := s.ListComments("s1")
	if len(comments) != 1 || comments[0].Body != "Task t1 is done" || comments[0].Author != (Author{Kind: AuthorUnknown}) {
		t.Errorf("comments = %+v, want the old one by an unknown author", comments)
	}
}

func TestUpdateComment_KeepsTheAuthorAndNamesAnotherEditor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	story := createStory(t, s, "S")
	task, lead := WorkAuthor("task-1"), SessionAuthor("lead")
	c, err := s.AddComment(ctx, story.ID, task, "report", false)
	if err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name   string
		editor Author
		body   string
		want   *Author
	}{
		{"saving it unchanged is not an edit", lead, "report", nil},
		{"another writer", lead, "rewritten", &lead},
		{"the author again", task, "corrected", nil},
	} {
		if _, err := s.UpdateComment(ctx, c.ID, step.editor, step.body, false); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if s, err = NewFileStore(dir); err != nil {
			t.Fatal(err)
		}
		got, _, _ := s.GetComment(c.ID)
		if got.Author != task || got.Body != step.body {
			t.Errorf("%s: comment = %+v, want %q still by the task", step.name, got, step.body)
		}
		if (got.EditedBy == nil) != (step.want == nil) || (step.want != nil && *got.EditedBy != *step.want) {
			t.Errorf("%s: edited by %+v, want %+v", step.name, got.EditedBy, step.want)
		}
	}
}

func TestEngine_StopCommentIsPockodes(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.stop(story.ID, "test", "why")

	comments, _ := f.store.ListComments(story.ID)
	if got := bodiesOf(CommentsBy(comments, string(AuthorPockode))); len(got) != 1 || got[0] != "why" {
		t.Errorf("Pockode's comments = %v, want the stop comment", got)
	}
}
