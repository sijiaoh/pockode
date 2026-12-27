import type { ContentOrigin, FileContent } from "../types/contents";
import { errorMessage } from "../utils/errorMessage";
import type { WorkflowAgentImageResult } from "./rpc/workflowAgent";
import { SUPERSEDED_TEXT } from "./workflowAgentRecord";

/** One image of a record once it has been asked for. */
export type RecordImage =
	| { status: "loading" }
	| {
			status: "loaded";
			attachmentId: string;
			file: FileContent;
			origin: ContentOrigin;
	  }
	| {
			status: "failed";
			/** What the strip's chip says. */
			headline: string;
			/** Why, in the viewer; absent for bytes that are no picture. */
			reason?: string;
			canRetry: boolean;
	  };

type Loaded = Extract<RecordImage, { status: "loaded" }>;

type Load = (
	name: string,
) => Promise<{ reply: WorkflowAgentImageResult; loaded?: Loaded }>;

const failed = (
	headline: string,
	reason: string | undefined,
	canRetry: boolean,
): RecordImage => ({ status: "failed", headline, reason, canRetry });

const COULD_NOT_LOAD = "Couldn't load image";

/**
 * The images of one workflow agent's record that were opened, by their name in
 * it. Held by the open level rather than by the image's entry, so a load
 * outlives the viewer it was started for and an opened image stays one while
 * its row is redrawn.
 */
export class RecordImages {
	private images = new Map<string, RecordImage>();
	private listeners = new Set<() => void>();
	private readonly request: Load;

	constructor(request: Load) {
		this.request = request;
	}

	subscribe = (listener: () => void) => {
		this.listeners.add(listener);
		return () => {
			this.listeners.delete(listener);
		};
	};

	/** Undefined for one nobody has opened. */
	get(name: string): RecordImage | undefined {
		return this.images.get(name);
	}

	/** Loads an image not asked for yet, or again one that failed. */
	load(name: string) {
		const image = this.images.get(name);
		if (image && !(image.status === "failed" && image.canRetry)) return;
		this.set(name, { status: "loading" });
		this.request(name).then(
			({ reply, loaded }) => this.set(name, loaded ?? refusal(reply)),
			(error: unknown) =>
				this.set(name, failed(COULD_NOT_LOAD, errorMessage(error), true)),
		);
	}

	private set(name: string, image: RecordImage) {
		this.images.set(name, image);
		for (const listener of this.listeners) listener();
	}
}

function refusal({ status, reason }: WorkflowAgentImageResult): RecordImage {
	switch (status) {
		case "not_image":
			return failed("Image can't be displayed", undefined, false);
		case "superseded":
			return failed(SUPERSEDED_TEXT, SUPERSEDED_TEXT, false);
		case "none":
			return failed(
				"Record can't be found",
				"Pockode kept no reference to this agent's record",
				false,
			);
		case "gone":
		case "empty":
			return failed(
				"Record no longer here",
				"This agent's record is no longer here",
				false,
			);
		default:
			return failed(COULD_NOT_LOAD, reason ?? "Unknown error", true);
	}
}
