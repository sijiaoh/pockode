package work

// AuthorKind is what sort of writer a comment came from.
type AuthorKind string

const (
	// AuthorWork is the agent running a work item; Author.WorkID names it.
	AuthorWork AuthorKind = "work"
	// AuthorSession is an agent in a chat that runs no work; Author.SessionID
	// names it.
	AuthorSession AuthorKind = "session"
	// AuthorUser is a person. Nothing writes one today — comments are read-only
	// over WebSocket — so it exists for the surface that first lets a person
	// comment.
	AuthorUser AuthorKind = "user"
	// AuthorPockode is Pockode itself: the engine saying why it stopped a work.
	AuthorPockode AuthorKind = "pockode"
	// AuthorUnknown is a comment stored before authors were recorded, or a call
	// that arrived without a session identity. It is never narrowed to a guess.
	AuthorUnknown AuthorKind = "unknown"
)

// Author is who wrote a comment. Comparable: two equal authors are the same
// writer, except that two unknowns are only equally unknown.
type Author struct {
	Kind      AuthorKind `json:"kind"`
	WorkID    string     `json:"work_id,omitempty"`
	SessionID string     `json:"session_id,omitempty"`
}

func WorkAuthor(workID string) Author { return Author{Kind: AuthorWork, WorkID: workID} }

func SessionAuthor(sessionID string) Author {
	return Author{Kind: AuthorSession, SessionID: sessionID}
}

// Ref is the one string that names this author, as work_comment_list's author
// argument takes it: the id where there is one, else the kind.
func (a Author) Ref() string {
	switch a.Kind {
	case AuthorWork:
		return a.WorkID
	case AuthorSession:
		return a.SessionID
	default:
		return string(a.Kind)
	}
}

// CommentsBy narrows comments to those whose author is named by ref
// (Author.Ref), keeping their order. Who last edited one does not count.
func CommentsBy(comments []Comment, ref string) []Comment {
	out := []Comment{}
	for _, c := range comments {
		if c.Author.Ref() == ref {
			out = append(out, c)
		}
	}
	return out
}

// normalize gives a comment stored before authors were recorded the author it
// honestly has.
func (c Comment) normalize() Comment {
	if c.Author.Kind == "" {
		c.Author = Author{Kind: AuthorUnknown}
	}
	return c
}
