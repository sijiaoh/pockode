import { createContext, useContext } from "react";

/**
 * The open session's `helper_for`, for the transcript's rows: in a helper
 * session the one system-origin message with no subtype is the prompt Pockode
 * sent (docs/helper-sessions-ui.md §3.4). Given by `ChatPanel` around the
 * transcript; absent everywhere else.
 *
 * A context rather than a prop because the rows are memoized several
 * renderers down, and this changes only with the session.
 */
const HelperForContext = createContext<string | undefined>(undefined);

export const HelperForProvider = HelperForContext.Provider;

export function useHelperFor(): string | undefined {
	return useContext(HelperForContext);
}
