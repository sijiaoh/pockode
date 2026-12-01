/**
 * How the client names the feature a helper session was made for
 * (docs/helper-sessions-ui.md §1). A new feature adds a row; a value missing
 * here is a helper session all the same, drawn with the generic wording.
 */
export interface HelperFeature {
	/** The feature, as a label: `Commit message draft`. */
	label: string;
	/** What Pockode was doing, for a sentence: `drafting a commit message`. */
	doing: string;
}

const FEATURES: Record<string, HelperFeature> = {
	commit_draft: {
		label: "Commit message draft",
		doing: "drafting a commit message",
	},
};

export function helperFeature(
	helperFor: string | undefined,
): HelperFeature | null {
	if (!helperFor) return null;
	return Object.hasOwn(FEATURES, helperFor) ? FEATURES[helperFor] : null;
}

/**
 * What stands where the composer would (docs/helper-sessions-ui.md §3.1). The
 * generic wording also covers a session known to be a helper only by a
 * refused send, before its detail has said which feature.
 */
export function helperReadOnlySentence(helperFor: string | undefined): string {
	const feature = helperFeature(helperFor);
	return feature
		? `Read-only — a record of Pockode ${feature.doing}.`
		: "Read-only — a record of an AI call Pockode made for you.";
}
