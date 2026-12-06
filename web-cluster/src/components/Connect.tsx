import { ConnectPanel, type ConnectPanelLan, Sheet } from "@pockode/shared";
import { useState } from "react";
import { useWSStore } from "../lib/wsStore";
import { CopyUrlButton } from "./CopyUrlButton";

interface ConnectProps {
	/** The node list's read: the page's one LAN subscription. */
	lan: ConnectPanelLan;
	onRetryLan: () => void;
}

/**
 * The header's Connect button and its sheet: the addresses another device
 * opens this cluster at (docs/connect-ui.md#the-cluster-panel). The cluster's
 * address only — from there, Open signs into any node, where a node's own
 * address would ask for a password nobody kept.
 */
export function Connect({ lan, onRetryLan }: ConnectProps) {
	const [open, setOpen] = useState(false);
	const remoteUrl = useWSStore((s) => s.remoteUrl);
	const remoteRead = useWSStore((s) => s.remoteUrlRead);
	const retryRemote = useWSStore((s) => s.retryRemoteUrl);

	return (
		<>
			<button
				type="button"
				onClick={() => setOpen(true)}
				aria-label="Connect another device"
				className="flex size-11 shrink-0 items-center justify-center rounded-lg text-th-text-secondary hover:bg-th-overlay-hover hover:text-th-text-primary"
			>
				<svg
					className="h-5 w-5"
					fill="none"
					stroke="currentColor"
					strokeWidth={2}
					strokeLinecap="round"
					strokeLinejoin="round"
					viewBox="0 0 24 24"
					aria-hidden="true"
				>
					<rect width="14" height="20" x="5" y="2" rx="2" ry="2" />
					<path d="M12 18h.01" />
				</svg>
			</button>

			{open && (
				<Sheet title="Connect" onClose={() => setOpen(false)}>
					<div className="space-y-3 p-4">
						<p className="text-sm text-th-text-secondary">
							Open this cluster on your phone or another device. It asks for
							this cluster's password.
						</p>
						<ConnectPanel
							remoteUrl={remoteUrl}
							remoteRead={remoteRead}
							onRetryRemote={() => retryRemote?.()}
							lan={lan}
							onRetryLan={onRetryLan}
							renderCopy={(url) => <CopyUrlButton url={url} />}
						/>
						<p className="text-xs text-th-text-muted">
							There, Open on a running node signs you in to it: its own password
							isn't needed.
						</p>
					</div>
				</Sheet>
			)}
		</>
	);
}
