package session

// HelperCommitDraft is SessionMeta.HelperFor of the session recording a commit
// message draft (git.commit.draft).
const HelperCommitDraft = "commit_draft"

// helperTitles are the titles helper sessions are created with, by feature.
// Fixed text rather than anything built from the call, for the reviewer's
// reason (PermissionReviewerTitle): nothing it could be built from stays true.
var helperTitles = map[string]string{
	HelperCommitDraft: "Commit message draft",
}

// helperTitle is the title a helper session for the feature is created with;
// a feature with no title of its own gets a generic one.
func helperTitle(feature string) string {
	if title, ok := helperTitles[feature]; ok {
		return title
	}
	return "Helper"
}
