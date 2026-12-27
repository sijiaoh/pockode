import { useQueryClient } from "@tanstack/react-query";
import { createContext, useMemo } from "react";
import { RecordImages } from "../lib/recordImages";
import { useWorktreeStore } from "../lib/worktreeStore";
import { useWSStore } from "../lib/wsStore";
import { attachmentQueryKey } from "./useAttachmentContent";

/**
 * The images of the record a transcript is drawn from, for the attachment strip
 * deep in it. Null everywhere else, where no image waits to be asked for.
 */
export const RecordImagesContext = createContext<RecordImages | null>(null);

interface Options {
	sessionId: string;
	/** The call that launched the run. */
	launchId: string;
	/** The agent in it. */
	index: number;
	/** The record on screen; another one has images of its own. */
	recordId: string | undefined;
}

export function useRecordImages({
	sessionId,
	launchId,
	index,
	recordId,
}: Options): RecordImages | null {
	const queryClient = useQueryClient();
	return useMemo(() => {
		if (!recordId) return null;
		return new RecordImages(async (image) => {
			const worktree = useWorktreeStore.getState().current;
			const reply = await useWSStore.getState().actions.loadWorkflowAgentImage({
				session_id: sessionId,
				tool_use_id: launchId,
				index,
				record_id: recordId,
				image,
			});
			const { status, attachment_id: id, file } = reply;
			if (status !== "ok" || !id || !file) return { reply };
			const source = { kind: "attachment", sessionId, id } as const;
			// What the thumbnail would ask for next is here already.
			queryClient.setQueryData(attachmentQueryKey(source), file);
			return {
				reply,
				loaded: {
					status: "loaded",
					attachmentId: id,
					file,
					origin: { ...source, worktree },
				},
			};
		});
	}, [queryClient, sessionId, launchId, index, recordId]);
}
