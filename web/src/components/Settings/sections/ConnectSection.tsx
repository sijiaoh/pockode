import { ConnectPanel } from "@pockode/shared";
import { useLanAddressesSubscription } from "../../../hooks/useLanAddressesSubscription";
import { useWSStore } from "../../../lib/wsStore";
import { CopyButton } from "../../ui";

/**
 * Where to open this Pockode from another device (docs/connect-ui.md).
 *
 * In a dev build the LAN addresses are not followed at all: they lead to the
 * Go server's port, which does not serve the page Vite is serving
 * (docs/connect-ui.md#development-mode).
 */
export default function ConnectSection() {
	const isDev = import.meta.env.DEV;
	const remoteUrl = useWSStore((s) => s.remoteUrl);
	const remoteRead = useWSStore((s) => s.remoteUrlRead);
	const retryRemote = useWSStore((s) => s.retryRemoteUrl);
	const { read, retry } = useLanAddressesSubscription(!isDev);

	return (
		<div className="space-y-2">
			<p className="text-xs text-th-text-muted">
				Open this Pockode on your phone or another device. It asks for this
				Pockode's password.
			</p>
			<ConnectPanel
				remoteUrl={remoteUrl}
				remoteRead={remoteRead}
				onRetryRemote={() => retryRemote?.()}
				lan={isDev ? { kind: "dev" } : read}
				onRetryLan={retry}
				renderCopy={(url) => (
					<CopyButton
						text={url}
						label="Copy URL"
						className="flex size-6 shrink-0 items-center justify-center rounded text-th-text-muted hover:bg-th-bg-tertiary focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent"
					/>
				)}
			/>
		</div>
	);
}
