package work

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
	"gopkg.in/yaml.v3"
)

// Message subtypes identify which system-driven prompt produced a message:
// values of agent.MessageSubtype, declared here because this package is what
// sends them. The client's type for the field is their union, generated with
// package permreview's (agent/wirets); the frontend maps them to display
// labels (Kickoff, Restart, ...).
const (
	MessageSubtypeKickoff      agent.MessageSubtype = "kickoff"
	MessageSubtypeRestart      agent.MessageSubtype = "restart"
	MessageSubtypeAutoContinue agent.MessageSubtype = "auto_continue"
	MessageSubtypeStepAdvance  agent.MessageSubtype = "step_advance"
	MessageSubtypeReopen       agent.MessageSubtype = "reopen"
	MessageSubtypeChildDone    agent.MessageSubtype = "child_done"
	// MessageSubtypeChildQuestion is a question one of this story's subtasks
	// posted, passed up in case the story can answer it without the user.
	// Unlike the two below it, it clears no wait: the subtask carries on, and
	// nothing the story was waiting for has happened.
	MessageSubtypeChildQuestion agent.MessageSubtype = "child_question"
	// MessageSubtypeChildQuestionSettled is a subtask's question that stopped
	// waiting — answered, declined or withdrawn — so that a story that
	// forwarded it can withdraw its copy. It clears no wait either.
	MessageSubtypeChildQuestionSettled agent.MessageSubtype = "child_question_settled"
	// MessageSubtypeWaitStranded is the counterpart of child_done for the case
	// where nothing is going to close: the parent's wait on its subtasks has
	// nothing left that could end it.
	MessageSubtypeWaitStranded agent.MessageSubtype = "wait_stranded"
	// The watched_story_* subtypes go to the session that started a story with
	// a watch (Work.Watcher), which need not be running any work at all: the
	// story closed, was stopped, or posted a question of its own.
	MessageSubtypeWatchedStoryClosed   agent.MessageSubtype = "watched_story_closed"
	MessageSubtypeWatchedStoryStopped  agent.MessageSubtype = "watched_story_stopped"
	MessageSubtypeWatchedStoryQuestion agent.MessageSubtype = "watched_story_question"
	// MessageSubtypeWatchedStoryQuestionSettled is the watcher's counterpart of
	// child_question_settled: a question watched_story_question told it about
	// stopped waiting, so a copy it forwarded can be withdrawn.
	MessageSubtypeWatchedStoryQuestionSettled agent.MessageSubtype = "watched_story_question_settled"
	// MessageSubtypeWorkUpdated tells a work's agent what changed in its work —
	// title, description, comments — since it was last told, by someone who
	// asked for it to be told. Sent at a turn boundary; changes waiting when the
	// work is started, restarted or reopened ride on that message instead.
	MessageSubtypeWorkUpdated agent.MessageSubtype = "work_updated"
)

// NewMessageMeta builds the summary metadata for a system message.
//
// w is the *receiving* work — the one whose session the message is delivered
// to, which is not always the work the message talks about (see
// agent.MessageMeta.WorkID). step is 1-indexed; pass total <= 0 to omit step
// info (e.g. stepless works).
func NewMessageMeta(w Work, step, total int) *agent.MessageMeta {
	meta := &agent.MessageMeta{
		WorkID:   w.ID,
		WorkType: string(w.Type()),
		Title:    w.Title,
	}
	if total > 0 && step >= 1 && step <= total {
		meta.Step = &agent.StepInfo{Current: step, Total: total}
	}
	return meta
}

//go:embed prompts.yaml
var promptsYAML []byte

// promptTemplates holds parsed templates from prompts.yaml.
type promptTemplates struct {
	PockodeMCPPrefix            string `yaml:"pockode_mcp_prefix"`
	RoleReference               string `yaml:"role_reference"`
	RoleInstructions            string `yaml:"role_instructions"`
	WorkContext                 string `yaml:"work_context"`
	WorkDescription             string `yaml:"work_description"`
	StoryBehaviorRules          string `yaml:"story_behavior_rules"`
	TaskRules                   string `yaml:"task_rules"`
	TaskStoryComments           string `yaml:"task_story_comments"`
	JobRules                    string `yaml:"job_rules"`
	LifecycleRules              string `yaml:"lifecycle_rules"`
	StoryRestartNudge           string `yaml:"story_restart_nudge"`
	TaskRestartNudge            string `yaml:"task_restart_nudge"`
	JobRestartNudge             string `yaml:"job_restart_nudge"`
	StoryReopenNudge            string `yaml:"story_reopen_nudge"`
	TaskReopenNudge             string `yaml:"task_reopen_nudge"`
	JobReopenNudge              string `yaml:"job_reopen_nudge"`
	StoryAutoContinueNudge      string `yaml:"story_auto_continue_nudge"`
	TaskAutoContinueNudge       string `yaml:"task_auto_continue_nudge"`
	JobAutoContinueNudge        string `yaml:"job_auto_continue_nudge"`
	StepAutoContinueNudge       string `yaml:"step_auto_continue_nudge"`
	ChildCompletionNudge        string `yaml:"child_completion_nudge"`
	ChildQuestionNudge          string `yaml:"child_question_nudge"`
	ChildQuestionReminderNudge  string `yaml:"child_question_reminder_nudge"`
	ChildQuestionSettledNudge   string `yaml:"child_question_settled_nudge"`
	StrandedWaitNudge           string `yaml:"stranded_wait_nudge"`
	WatchedStoryEnded           string `yaml:"watched_story_ended"`
	WatchedStoryQuestion        string `yaml:"watched_story_question"`
	WatchedStoryQuestionSettled string `yaml:"watched_story_question_settled"`
	WorkUpdatesSection          string `yaml:"work_updates_section"`
	StepAdvanceSection          string `yaml:"step_advance_section"`
	CurrentStepSection          string `yaml:"current_step_section"`
	RestartStepNote             string `yaml:"restart_step_note"`
	ReopenStepNote              string `yaml:"reopen_step_note"`
	PastLastStepSection         string `yaml:"past_last_step_section"`
	UnreadStepsNote             string `yaml:"unread_steps_note"`
	PockodeLeadSkill            string `yaml:"pockode_lead_skill"`
}

var prompts promptTemplates

func init() {
	if err := yaml.Unmarshal(promptsYAML, &prompts); err != nil {
		panic("failed to parse prompts.yaml: " + err.Error())
	}
}

// compiledTemplates caches parsed templates keyed by their source string.
// The prompt strings are compile-time constants (from embedded prompts.yaml),
// so each is parsed once and reused across the many messages built per session.
// *template.Template.Execute is safe for concurrent use.
var compiledTemplates sync.Map // map[string]*template.Template

// render executes a template string with the given data.
func render(tmplStr string, data any) string {
	compiled, ok := compiledTemplates.Load(tmplStr)
	if !ok {
		tmpl, err := template.New("").Parse(tmplStr)
		if err != nil {
			// Template parse errors should be caught during development
			panic("invalid template: " + err.Error())
		}
		compiled, _ = compiledTemplates.LoadOrStore(tmplStr, tmpl)
	}

	var buf bytes.Buffer
	if err := compiled.(*template.Template).Execute(&buf, data); err != nil {
		panic("template execution failed: " + err.Error())
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// storyBehaviorRules is the coordinator half of a story's prompt.
//
// A function, not a package-level var: initialisers of vars that depend on no
// other var run *before* init(), so a var holding this ran against a zero
// promptTemplates and every story prompt shipped without its coordinator rules —
// silently, because the test asserting they were present was comparing against
// that same empty string.
func storyBehaviorRules() string {
	return render(prompts.StoryBehaviorRules, nil)
}

func roleReference(agentRoleID string) string {
	return render(prompts.RoleReference, map[string]string{
		"AgentRoleID": agentRoleID,
	})
}

// lifecycleRules is the one explanation of how the engine drives a work, told to
// every type alike. The numbers in it are read from the constants that actually
// govern the behaviour, so a prompt cannot promise an allowance or a
// deadline the server does not keep.
func lifecycleRules(w Work) string {
	return render(prompts.LifecycleRules, map[string]any{
		"ID":        w.ID,
		"IsStory":   w.Type() == WorkTypeStory,
		"MaxNudges": DefaultMaxNudges,
	})
}

// buildBase builds the common part of the messages sent while a work runs. It
// names the role and the work, and the tools that read them for an agent that
// has lost its memory; the texts themselves are in the opening messages only.
func buildBase(r Recipient) string {
	return buildRules(r, roleReference(r.AgentRoleID), render(prompts.WorkContext, map[string]string{
		"Title": r.Title,
		"ID":    r.ID,
	}))
}

// buildRules builds what every message to a work carries, around the given
// sections about its role and about the work itself.
//
// Everything that is true of every work Pockode drives lives in the lifecycle
// section; what is left in the per-type rules is only what differs — how a
// coordinator splits a story up, where a task reports to, and that a job has
// neither. Saying step_done twice in one message was how the old prompts
// drifted: each send site repeated its own half-remembered version of the rule.
func buildRules(r Recipient, role, workCtx string) string {
	w := r.Work
	sections := []string{render(prompts.PockodeMCPPrefix, nil), role, workCtx}
	switch w.Type() {
	case WorkTypeStory:
		sections = append(sections, storyBehaviorRules())
	case WorkTypeTask:
		sections = append(sections, render(prompts.TaskRules, map[string]string{
			"StoryID":    w.StoryID,
			"StoryTitle": r.StoryTitle,
		}))
	case WorkTypeJob:
		sections = append(sections, render(prompts.JobRules, nil))
	default:
		panicNoTemplate(w.Type())
	}
	sections = append(sections, lifecycleRules(w))

	return strings.Join(sections, "\n\n")
}

// byType picks the template written for w's type. Every type is named here and
// in buildRules, so a type added later cannot fall through to another's wording
// unnoticed: it panics on the first message built for it.
func byType(w Work, story, task, job string) string {
	switch w.Type() {
	case WorkTypeStory:
		return story
	case WorkTypeTask:
		return task
	case WorkTypeJob:
		return job
	default:
		panicNoTemplate(w.Type())
		return ""
	}
}

func panicNoTemplate(t WorkType) {
	panic("no prompt template for work type " + string(t))
}

// quotedText is a text of the user's as a message quotes it whole: between a
// pair of tags that appear in none of the texts the message quotes whole, so
// that no heading, tag or instruction in it can be taken for the end of the
// quote. The template names Tag, and writes Text out without ever parsing it.
type quotedText struct {
	Tag  string
	Text string
}

// quoteText quotes text, or returns nil when there is nothing to read in it.
// beside is the other text quoted whole in the same message.
//
// The text is never cut, whatever its length, unlike what updateTextLimit
// holds for. The agent is told that this is its brief and that it need not
// fetch it, so a cut would either lose part of the brief or cost the very call
// the message saves, and an agent reading the text with work_get would take in
// as much. A text too long for the CLI fails the send, which is reported; a cut
// would pass unnoticed.
func quoteText(name, text, beside string) *quotedText {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	both := text + "\n" + beside
	tag := name
	for n := 2; strings.Contains(both, "<"+tag) || strings.Contains(both, "</"+tag); n++ {
		tag = fmt.Sprintf("%s-%d", name, n)
	}
	return &quotedText{Tag: tag, Text: text}
}

// buildOpening is the base of the messages that set a work going — kickoff,
// restart and reopen — as opposed to the ones sent while it runs. It carries
// the role's instructions and the work's description, so that the agent can
// begin without fetching either, and sends a task to read its story's comments.
//
// instructions are the role's, nil when they could not be read. toldBefore says
// whether the agent may have been told of the work earlier, which is what makes
// "it has changed" mean something.
func buildOpening(c OpeningContent, instructions *string, toldBefore bool) string {
	roleText := ""
	if instructions != nil {
		roleText = *instructions
	}
	role := render(prompts.RoleInstructions, map[string]any{
		"AgentRoleID":  c.AgentRoleID,
		"Unreadable":   instructions == nil,
		"Instructions": quoteText("role_instructions", roleText, c.Body),
	})
	u := c.Updates
	workCtx := render(prompts.WorkDescription, map[string]any{
		"Title":              c.Title,
		"ID":                 c.ID,
		"Description":        quoteText("description", c.Body, roleText),
		"TitleChanged":       toldBefore && u != nil && u.Title != nil,
		"DescriptionChanged": toldBefore && u != nil && u.Body != nil,
	})

	msg := buildRules(c.Recipient, role, workCtx)
	if c.Type() != WorkTypeTask {
		return msg
	}
	return msg + "\n\n" + render(prompts.TaskStoryComments, map[string]string{
		"StoryID": c.StoryID,
	})
}

// withOpeningUpdates appends the changes an opening message carries. The title
// and description are left out: the message has quoted both as they are now,
// and said there that they changed.
func withOpeningUpdates(msg string, c OpeningContent) string {
	if c.Updates == nil {
		return msg
	}
	return withUpdates(msg, c.Work, &PendingUpdates{Comments: c.Updates.Comments})
}

// updateTextLimit is how many characters of one thing — a description, one
// comment — a message quotes before cutting it short, and updateCommentLimit
// how many comments it quotes at most. They hold for a work_updated notice and
// for the report child_done carries alike: a message lands in the agent's
// context whole, and a pasted log or a burst of edits would otherwise crowd out
// the work it is about; everything cut is one tool call away, and the message
// says which.
const (
	updateTextLimit    = 4000
	updateCommentLimit = 10
)

// truncationMark ends a text cut short. The message quotes it to say which
// texts were cut, which is why it is passed to the template rather than
// written there again.
const truncationMark = "[…cut short]"

// quotedComment is a comment as a message quotes it.
type quotedComment struct {
	ID        string
	CreatedAt string
	Body      string
}

type quotedUpdateComment struct {
	quotedComment
	Edited bool
}

// quotedReportComment is a comment of a closed task's. EditedBy is set when
// the text is someone else's, so that it is not read as the task's own words.
type quotedReportComment struct {
	quotedComment
	EditedBy string
}

func quoteComment(c Comment) (q quotedComment, cut bool) {
	body, cut := clip(c.Body)
	return quotedComment{ID: c.ID, CreatedAt: c.CreatedAt.Format(time.RFC3339), Body: body}, cut
}

// newestComments keeps the last updateCommentLimit of comments, which are
// oldest first, and counts the ones left out. The latest word on a work is the
// one most likely to change what its agent does.
func newestComments[T any](comments []T) (kept []T, omitted int) {
	omitted = max(0, len(comments)-updateCommentLimit)
	return comments[omitted:], omitted
}

// clip cuts s to updateTextLimit characters, reporting whether it did.
func clip(s string) (string, bool) {
	runes := []rune(s)
	if len(runes) <= updateTextLimit {
		return s, false
	}
	return string(runes[:updateTextLimit]) + " " + truncationMark, true
}

// buildUpdatesSection renders the changes u carries, or "" when u carries
// none.
func buildUpdatesSection(w Work, u *PendingUpdates) string {
	if u == nil || (u.Title == nil && u.Body == nil && len(u.Comments) == 0) {
		return ""
	}
	data := map[string]any{
		"ID":      w.ID,
		"IsStory": w.Type() == WorkTypeStory,
	}
	truncated := false
	if u.Title != nil {
		title, cut := clip(*u.Title)
		truncated = truncated || cut
		data["HasTitle"], data["Title"] = true, title
	}
	if u.Body != nil {
		body, cut := clip(*u.Body)
		truncated = truncated || cut
		data["HasBody"], data["Body"] = true, body
	}
	comments, omitted := newestComments(u.Comments)
	quoted := make([]quotedUpdateComment, len(comments))
	for i, c := range comments {
		q, cut := quoteComment(c.Comment)
		truncated = truncated || cut
		quoted[i] = quotedUpdateComment{quotedComment: q, Edited: c.Edited}
	}
	data["Comments"] = quoted
	data["Omitted"] = omitted
	data["Truncated"] = truncated
	data["Mark"] = truncationMark
	return render(prompts.WorkUpdatesSection, data)
}

// withUpdates appends the changes u carries to a message, if it carries any.
func withUpdates(msg string, w Work, u *PendingUpdates) string {
	if section := buildUpdatesSection(w, u); section != "" {
		return msg + "\n\n" + section
	}
	return msg
}

// BuildWorkUpdatedMessage tells a work's agent what changed in its work since
// it was last told. u must carry something: the engine only sends one for a
// claim that has changes in it.
func BuildWorkUpdatedMessage(r Recipient, u PendingUpdates) string {
	return withUpdates(buildBase(r), r.Work, &u)
}

// formatStepSection creates the step instruction section.
// Format: "## Current Step\nStep N of M\n\n<step content>"
func formatStepSection(workID string, steps []string, stepIndex int) string {
	if len(steps) == 0 || stepIndex < 0 || stepIndex >= len(steps) {
		return ""
	}
	return render(prompts.CurrentStepSection, map[string]any{
		"CurrentStep": stepIndex + 1,
		"TotalSteps":  len(steps),
		"StepPrompt":  steps[stepIndex],
		"ID":          workID,
	})
}

// withCurrentStep appends the step a work being set going is on, led in by note
// if there is one, or says that it is past the last one. What it says is what
// StepDone will do next with the same steps.
func withCurrentStep(msg, note string, w Work, steps []string) string {
	if len(steps) == 0 {
		return msg
	}
	if section := formatStepSection(w.ID, steps, w.CurrentStep); section != "" {
		if note != "" {
			msg += "\n\n" + render(note, nil)
		}
		return msg + "\n\n" + section
	}
	return msg + "\n\n" + render(prompts.PastLastStepSection, map[string]any{
		"ReachedStep": w.CurrentStep + 1,
		"TotalSteps":  len(steps),
		"ID":          w.ID,
	})
}

// BuildKickoffMessageWithSteps creates the kickoff message with step instructions.
// instructions are the role's, nil when they could not be read. The step is the
// one the work is on, which is not always the first: a work whose session is
// gone is restarted with a kickoff.
func BuildKickoffMessageWithSteps(c OpeningContent, instructions *string, steps []string) string {
	return withOpeningUpdates(withCurrentStep(buildOpening(c, instructions, false), "", c.Work, steps), c)
}

// BuildRestartMessage appends a restart nudge and the current step to the
// opening when a stopped work item is restarted. instructions are the role's,
// nil when they could not be read, and steps are the role's as they are now.
func BuildRestartMessage(c OpeningContent, instructions *string, steps []string) string {
	base := buildOpening(c, instructions, true)

	nudge := render(byType(c.Work, prompts.StoryRestartNudge, prompts.TaskRestartNudge, prompts.JobRestartNudge), nil)

	return withOpeningUpdates(withCurrentStep(base+"\n\n"+nudge, prompts.RestartStepNote, c.Work, steps), c)
}

// BuildAutoContinuationMessage appends a nudge to the base message when a turn
// ended without the agent saying it was done or what it is waiting for. The
// nudge names the three things it was looking for, because "carry on" alone
// never told an agent how to make the nudging stop.
func BuildAutoContinuationMessage(r Recipient) string {
	base := buildBase(r)

	nudge := render(byType(r.Work, prompts.StoryAutoContinueNudge, prompts.TaskAutoContinueNudge, prompts.JobAutoContinueNudge), nil)

	return base + "\n\n" + nudge
}

// BuildAutoContinuationMessageWithSteps creates the auto-continuation message with step context.
// When the work has steps configured, the message prompts the agent to check if the current step is complete.
func BuildAutoContinuationMessageWithSteps(r Recipient, steps []string, currentStep int) string {
	base := buildBase(r)

	// No steps or invalid index: fall back to standard message
	if len(steps) == 0 || currentStep < 0 || currentStep >= len(steps) {
		return BuildAutoContinuationMessage(r)
	}

	stepSection := formatStepSection(r.ID, steps, currentStep)

	nudge := render(prompts.StepAutoContinueNudge, map[string]any{
		"CurrentStep": currentStep + 1,
		"TotalSteps":  len(steps),
		"ID":          r.ID,
		"IsStory":     r.Type() == WorkTypeStory,
	})

	return base + "\n\n" + stepSection + "\n\n" + nudge
}

// BuildChildCompletionMessage tells a parent that one of its children closed,
// and carries the child's report: the comments it wrote on the parent.
//
// storyComments are all of the parent's comments, not only the child's, because
// "it left no comment" is only as true as the authors recorded: a comment from
// before authors were, written since the child was created, may be its report,
// and the message says so instead of claiming there is none. Every comment of
// the child's is carried, whichever run of it wrote them — a task closed,
// reopened and closed again may have added nothing the second time, and the
// parent may have lost its memory of the first.
//
// waitCleared says whether this closure ended the parent's wait, and it is a
// parameter rather than a read of parent.Wait because the caller reads that
// field before the transition and this runs after it
// (Engine.notifyParentOfChild). It is false for a parent that had declared no
// wait — a story still working through its own turn when a subtask happened to
// close. Telling that one its wait was cleared would name something it never
// had, and invite it to "wait again" with story_wait when it has nothing it is
// ready to stop for.
func BuildChildCompletionMessage(parent, child Work, storyComments []Comment, waitCleared bool) string {
	base := buildBase(Recipient{Work: parent})

	report, omitted := newestComments(CommentsBy(storyComments, WorkAuthor(child.ID).Ref()))
	quoted := make([]quotedReportComment, len(report))
	truncated := false
	for i, c := range report {
		q, cut := quoteComment(c)
		truncated = truncated || cut
		quoted[i] = quotedReportComment{quotedComment: q}
		if c.EditedBy != nil {
			quoted[i].EditedBy = c.EditedBy.Ref()
		}
	}
	unattributed := 0
	for _, c := range storyComments {
		if c.Author.Kind == AuthorUnknown && !c.CreatedAt.Before(child.CreatedAt) {
			unattributed++
		}
	}

	nudge := render(prompts.ChildCompletionNudge, map[string]any{
		"ChildTitle":    child.Title,
		"ChildID":       child.ID,
		"ID":            parent.ID,
		"WaitCleared":   waitCleared,
		"Comments":      quoted,
		"Omitted":       omitted,
		"Truncated":     truncated,
		"Mark":          truncationMark,
		"Unattributed":  unattributed,
		"UnknownAuthor": string(AuthorUnknown),
	})

	return base + "\n\n" + nudge
}

// BuildChildQuestionMessage tells a story that one of its subtasks asked the
// user something, and hands it the two ways forward. qs are the questions one
// question_post call asked, quoted together in the order they were asked.
//
// Each question is quoted in full, options and all, because the story is being
// asked to consider answering it and cannot fetch it: the question lives on the
// subtask's session, not on the work item. Both halves of a question's
// identity travel with it — the session it is waiting in and its request id —
// because a fork can leave one request id waiting in two sessions, and a story
// given only the id would have to spend a refused call to find that out.
func BuildChildQuestionMessage(parent Work, childTitle, childID, childSessionID string, qs []session.PendingQuestion) string {
	base := buildBase(Recipient{Work: parent})

	nudge := render(prompts.ChildQuestionNudge, map[string]any{
		"ChildTitle":     childTitle,
		"ChildID":        childID,
		"ChildSessionID": childSessionID,
		"Questions":      quotedQuestions(qs),
		"AnyOptions":     anyOptions(qs),
	})

	return base + "\n\n" + nudge
}

// quotedQuestion is a posted question as a message quotes it to an agent that
// may answer it: the options flattened to the labels an answer names, and the
// ones the asker recommended named again on their own. The asker's own pick is
// what an agent deciding in the user's place most needs to see, and it is kept
// out of the options line so that no marker can be copied into an answer.
type quotedQuestion struct {
	Header      string
	Question    string
	RequestID   string
	Options     string
	Recommended string
	MultiSelect bool
}

// anyOptions reports whether any of qs offered something to pick, which is
// whether pointing at question_answer's `answers` means anything: with no list
// a label could come from, the server refuses one.
func anyOptions(qs []session.PendingQuestion) bool {
	for _, q := range qs {
		if len(q.Options) > 0 {
			return true
		}
	}
	return false
}

func quoteQuestion(q session.PendingQuestion) quotedQuestion {
	labels := make([]string, 0, len(q.Options))
	var recommended []string
	for _, o := range q.Options {
		labels = append(labels, o.Label)
		if o.Recommended {
			recommended = append(recommended, o.Label)
		}
	}
	return quotedQuestion{
		Header:      q.Header,
		Question:    q.Question,
		RequestID:   q.RequestID,
		Options:     strings.Join(labels, " | "),
		Recommended: strings.Join(recommended, " | "),
		MultiSelect: q.MultiSelect,
	}
}

func quotedQuestions(qs []session.PendingQuestion) []quotedQuestion {
	out := make([]quotedQuestion, len(qs))
	for i, q := range qs {
		out[i] = quoteQuestion(q)
	}
	return out
}

// settledQuestion is a question that stopped waiting, as a message tells an
// agent that may have forwarded it: which question, and how it was settled in
// one phrase. The phrase is written here rather than in the template because
// it carries the answer, and an answer has one wording (agent.QuestionAnswer.Line).
type settledQuestion struct {
	Header    string
	Question  string
	RequestID string
	Outcome   string
}

// asker is what the message calls the work that asked: "task" or "story".
func describeSettled(qs []agent.SettledQuestion, asker string) []settledQuestion {
	out := make([]settledQuestion, len(qs))
	for i, q := range qs {
		out[i] = settledQuestion{
			Header:    q.Question.Header,
			Question:  q.Question.Question,
			RequestID: q.Question.RequestID,
			Outcome:   settledOutcome(q, asker),
		}
	}
	return out
}

func settledOutcome(q agent.SettledQuestion, asker string) string {
	if a := q.Answer; a != nil {
		if a.Declined {
			// "Declined" already says what Line's "(not answering)" would; only
			// a note is left to quote.
			outcome := "Declined by " + a.ResolvedBy.Describe()
			if a.Note != "" {
				outcome += " — note: " + a.Note
			}
			return outcome
		}
		return fmt.Sprintf("Answered by %s: %s", a.ResolvedBy.Describe(), a.Line())
	}
	switch q.Reason {
	case agent.ReasonStepDone:
		return "Withdrawn: the " + asker + " completed the step it was asked in"
	case agent.ReasonWorkClosed:
		return "Withdrawn: the " + asker + " was closed"
	case "":
		return "Withdrawn by the " + asker + " itself"
	default:
		return "Withdrawn: " + string(q.Reason)
	}
}

// BuildChildQuestionSettledMessage tells a story that questions one of its
// subtasks asked are no longer waiting, and how each was settled, so that a
// story asking the user a copy of one withdraws it. qs are the questions one
// act settled.
func BuildChildQuestionSettledMessage(parent Work, childTitle, childID, childSessionID string, qs []agent.SettledQuestion) string {
	base := buildBase(Recipient{Work: parent})

	nudge := render(prompts.ChildQuestionSettledNudge, map[string]any{
		"ChildTitle":     childTitle,
		"ChildID":        childID,
		"ChildSessionID": childSessionID,
		"Questions":      describeSettled(qs, "task"),
		"AnyAnswered":    anyAnswered(qs),
	})

	return base + "\n\n" + nudge
}

// anyAnswered reports whether any of qs was settled with an answer, which is
// whether there is anything to carry on with: a withdrawal settles a question
// without saying what the answer would have been.
func anyAnswered(qs []agent.SettledQuestion) bool {
	for _, q := range qs {
		if q.Answer != nil && !q.Answer.Declined {
			return true
		}
	}
	return false
}

// BuildChildQuestionReminderMessage tells a story that its subtasks are still
// waiting on questions it has neither answered nor taken to the user.
//
// Every question is quoted rather than counted, for the same reason the first
// message quotes one: the story cannot fetch them, and it is being asked to
// decide about each. Each carries both halves of a question's identity — the
// session it is waiting in and its request id — so that a story with several
// can answer them without a refusal telling it which is which.
func BuildChildQuestionReminderMessage(parent Work, pending []childQuestion) string {
	base := buildBase(Recipient{Work: parent})

	nudge := render(prompts.ChildQuestionReminderNudge, map[string]any{"Questions": pending})

	return base + "\n\n" + nudge
}

// BuildStrandedWaitMessage tells a parent that its wait on its subtasks has
// nothing left that could end it, and what became of the last one.
//
// exit is a parameter for the same reason waitCleared is one above: only the
// caller knows which of the three shapes it was, and the three differ in the way
// back — a stopped or unstarted subtask is restarted, a deleted one is replaced.
// Collapsing them into "the subtask is gone" would send the agent looking for
// story_start / task_start on an ID that no longer exists.
func BuildStrandedWaitMessage(parent Work, childTitle, childID string, exit childExit) string {
	base := buildBase(Recipient{Work: parent})

	nudge := render(prompts.StrandedWaitNudge, map[string]any{
		"ChildTitle": childTitle,
		"ChildID":    childID,
		"ID":         parent.ID,
		"Exit":       string(exit),
	})

	return base + "\n\n" + nudge
}

// BuildWatchedStoryEndedMessage tells a watcher that the story it watches
// closed or was stopped. It carries no buildBase: the watcher is often a plain
// chat, and when it does run a work its own context is not what this is about.
func BuildWatchedStoryEndedMessage(story Work) string {
	return render(prompts.WatchedStoryEnded, map[string]any{
		"Title":  story.Title,
		"ID":     story.ID,
		"Status": string(story.Status),
	})
}

// BuildWatchedStoryQuestionMessage tells a watcher that the story it watches
// asked the user something. Quoted in full with both halves of each question's
// identity, and all of one call's questions in one message, for the reasons
// BuildChildQuestionMessage gives.
func BuildWatchedStoryQuestionMessage(story Work, qs []session.PendingQuestion) string {
	return render(prompts.WatchedStoryQuestion, map[string]any{
		"Title":      story.Title,
		"ID":         story.ID,
		"SessionID":  story.SessionID,
		"Questions":  quotedQuestions(qs),
		"AnyOptions": anyOptions(qs),
	})
}

// BuildWatchedStoryQuestionSettledMessage tells a watcher that questions the
// story it watches asked are no longer waiting, and how each was settled, so
// that a watcher asking the user a copy of one withdraws it. No buildBase, for
// the reason BuildWatchedStoryEndedMessage gives.
func BuildWatchedStoryQuestionSettledMessage(story Work, qs []agent.SettledQuestion) string {
	return render(prompts.WatchedStoryQuestionSettled, map[string]any{
		"Title":     story.Title,
		"ID":        story.ID,
		"SessionID": story.SessionID,
		"Questions": describeSettled(qs, "story"),
	})
}

// BuildStepAdvanceMessage creates the message sent when advancing to the next step.
// stepNum is 1-indexed (the step we are advancing TO), totalSteps is the total count.
func BuildStepAdvanceMessage(r Recipient, stepPrompt string, stepNum, totalSteps int) string {
	base := buildBase(r)

	stepSection := render(prompts.StepAdvanceSection, map[string]any{
		"PrevStep":    stepNum - 1,
		"TotalSteps":  totalSteps,
		"CurrentStep": stepNum,
		"StepPrompt":  stepPrompt,
		"ID":          r.ID,
	})

	return base + "\n\n" + stepSection
}

// BuildReopenMessage appends a reopen nudge and the current step to the opening
// when a closed work item is reopened. instructions are the role's, nil when
// they could not be read, and steps are the role's as they are now, empty when
// it has none or they could not be read.
//
// The step is worth telling although the work once finished it: closing and
// reopening both leave CurrentStep alone, so the work is on the step it closed
// on, and the next step_done is judged from there. That closes the work again,
// or, if the role has gained steps since, moves it on to the first new one.
func BuildReopenMessage(c OpeningContent, instructions *string, steps []string) string {
	base := buildOpening(c, instructions, true)

	nudge := render(byType(c.Work, prompts.StoryReopenNudge, prompts.TaskReopenNudge, prompts.JobReopenNudge), nil)

	msg := withCurrentStep(base+"\n\n"+nudge, prompts.ReopenStepNote, c.Work, steps)
	if instructions == nil && len(steps) == 0 {
		msg += "\n\n" + render(prompts.UnreadStepsNote, map[string]int{"ReachedStep": c.CurrentStep + 1})
	}
	return withOpeningUpdates(msg, c)
}

// BuildPockodeLeadSkill is the body of the built-in pockode-lead skill; why it
// is a work prompt is beside its template, pockode_lead_skill.
func BuildPockodeLeadSkill() string {
	return render(prompts.PockodeLeadSkill, nil)
}
