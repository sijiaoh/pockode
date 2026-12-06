import { type ReactNode, useId, useState } from "react";
import {
	type ConnectTarget,
	connectTargets,
	connectTargetTitle,
} from "../utils/connectTargets.ts";
import type { LanAddressesRead } from "../utils/lanAddresses.ts";
import type { RemoteUrlRead } from "../utils/remoteUrl.ts";
import { MEDIA_QUERIES } from "../utils/responsive.ts";
import { QrCode } from "./QrCode.tsx";
import { Spinner } from "./Spinner.tsx";

/** `dev`: the page is a Vite dev build, which no LAN URL opens. */
export type ConnectPanelLan = LanAddressesRead | { kind: "dev" };

export interface ConnectPanelProps {
	/**
	 * The relay's URL; empty when remote access is off — or, unless
	 * `remoteRead` is `following`, when there may be one nobody has read.
	 */
	remoteUrl: string;
	remoteRead: RemoteUrlRead;
	onRetryRemote: () => void;
	lan: ConnectPanelLan;
	onRetryLan: () => void;
	/** Defaults to `location.hostname`. */
	pageHostname?: string;
	/**
	 * The frontend's own copy control for a URL — sized and named by the
	 * frontend, and nothing where the page has no clipboard
	 * (docs/cli-login-ui.md#copying).
	 */
	renderCopy: (url: string) => ReactNode;
}

const textButtonClass =
	"inline-flex min-h-9 items-center rounded-md px-2 text-sm text-th-accent hover:bg-th-bg-tertiary focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent pointer-coarse:min-h-11";

const noteClass = "text-xs text-th-text-muted";

/**
 * The addresses another device opens this Pockode (or cluster) at, with one
 * QR code for the one picked. The design, every state and why:
 * docs/connect-ui.md. The words around the card are the caller's, and so is
 * its width: it fills a block-level parent and lays itself out by that width
 * (a container query), so a shrink-to-fit parent — an unsized flex item, an
 * inline-block — would collapse it.
 */
export function ConnectPanel({
	remoteUrl,
	remoteRead,
	onRetryRemote,
	lan,
	onRetryLan,
	pageHostname = location.hostname,
	renderCopy,
}: ConnectPanelProps) {
	const ids = useId();
	const qrId = `${ids}-qr`;

	// Read once: after mount the fold is the user's, and a resize across the
	// boundary does not take it back.
	const [qrShown, setQrShown] = useState(
		() => window.matchMedia(MEDIA_QUERIES.atLeastRegular).matches,
	);
	const [heldKey, setHeldKey] = useState<string | null>(null);

	const targets = connectTargets({
		remoteUrl,
		lan: lan.kind === "addresses" ? lan.lan : null,
		pageHostname,
	});

	// The row the code is drawn for is held from the moment the code is drawn,
	// so the relay coming up or a reorder never swaps it mid-scan; only the
	// held row going moves it, to the first. Hidden, nothing is held, so Show
	// gives whatever leads by then. Adjusted during render rather than in an
	// effect so a wrong code is never painted.
	const heldStillThere =
		heldKey !== null && targets.some((t) => t.key === heldKey);
	const wantedKey = !qrShown
		? null
		: heldStillThere
			? heldKey
			: (targets[0]?.key ?? null);
	if (wantedKey !== heldKey) setHeldKey(wantedKey);
	const qrTarget = targets.find((t) => t.key === wantedKey);

	// Only a followed empty URL says remote access is off; once following has
	// failed, or while it is read again, the page does not know.
	const remoteOff = !remoteUrl && remoteRead.kind === "following";
	if (remoteOff && lan.kind === "addresses" && lan.lan.addresses.length === 0) {
		return (
			<Card>
				<p className="text-sm text-th-text-secondary">
					No address another device can use: remote access is off, and this
					machine has no network address to offer.
				</p>
			</Card>
		);
	}

	const withRadios = qrShown && targets.length > 1;
	const hasLanRow = targets.some((t) => t.kind === "lan");
	const hasRows = targets.length > 0;

	const content = (
		<div className="min-w-0 space-y-3">
			{hasRows && (
				<Rows
					targets={targets}
					withRadios={withRadios}
					checkedKey={wantedKey}
					onPick={setHeldKey}
					renderCopy={renderCopy}
				/>
			)}
			<RemoteStatus
				read={remoteRead}
				hasUrl={remoteUrl !== ""}
				onRetry={onRetryRemote}
			/>
			<LanStatus lan={lan} onRetry={onRetryLan} />
			{hasLanRow && (
				<p className={noteClass}>
					Local network links use plain HTTP: the password and your work cross
					the network unencrypted. Use them on networks you trust.
				</p>
			)}
			{remoteOff && lan.kind !== "dev" && (
				<p className={noteClass}>
					Remote access is off, so only devices on a network this machine is on
					can connect.
				</p>
			)}
		</div>
	);

	if (!hasRows) return <Card>{content}</Card>;

	const besideClass = qrShown
		? "@min-[35rem]:grid-cols-[auto_minmax(0,1fr)] @min-[35rem]:gap-x-6"
		: "";
	// Beside or under by the card's own width, not the viewport's: a modal
	// sheet's card is ~400px at any viewport. 35rem is measured (a remote URL
	// unbroken beside the code), and arbitrary rather than a `--container-*`
	// token, which every stylesheet compiling this package would have to
	// declare — silently nothing where one forgot. docs/connect-ui.md#the-panels-width-comes-from-its-container
	return (
		<div className="@container">
			<Card className={`grid grid-cols-1 gap-y-3 ${besideClass}`}>
				<div
					className={
						qrShown ? "@min-[35rem]:col-start-2 @min-[35rem]:row-start-1" : ""
					}
				>
					{content}
				</div>
				<div className="border-t border-th-border pt-2 @min-[35rem]:col-span-full @min-[35rem]:row-start-2">
					<button
						type="button"
						aria-expanded={qrShown}
						aria-controls={qrId}
						onClick={() => setQrShown((shown) => !shown)}
						className={`-ml-2 ${textButtonClass}`}
					>
						{qrShown ? "Hide QR code" : "Show QR code"}
					</button>
				</div>
				{/* Below the button in one column, so the button stays under the
				    thumb that pressed it; a column of its own left of the rows
				    once the card is wide enough. Mounted while hidden so
				    aria-controls always resolves. */}
				<div
					id={qrId}
					hidden={!qrShown}
					className="flex flex-col items-center gap-1 @min-[35rem]:col-start-1 @min-[35rem]:row-start-1 @min-[35rem]:self-start"
				>
					{qrTarget && (
						<>
							<QrCode
								value={qrTarget.url}
								label={`QR code for ${qrTarget.url}`}
							/>
							<p className="text-center text-xs">
								<span className="text-th-text-muted">Scan to open</span>{" "}
								<span className="text-th-text-secondary">
									{connectTargetTitle(qrTarget.kind)}
								</span>
							</p>
						</>
					)}
				</div>
			</Card>
		</div>
	);
}

function Card({
	className = "",
	children,
}: {
	className?: string;
	children: ReactNode;
}) {
	return (
		<div
			className={`rounded-lg border border-th-border bg-th-bg-secondary px-4 py-3 ${className}`}
		>
			{children}
		</div>
	);
}

function Rows({
	targets,
	withRadios,
	checkedKey,
	onPick,
	renderCopy,
}: {
	targets: ConnectTarget[];
	withRadios: boolean;
	checkedKey: string | null;
	onPick: (key: string) => void;
	renderCopy: (url: string) => ReactNode;
}) {
	const name = useId();
	const rows = targets.map((target) => {
		const title = (
			<span>
				<span className="text-sm text-th-text-primary">
					{connectTargetTitle(target.kind)}
				</span>
				{target.interface && (
					<span className="ml-2 text-xs text-th-text-muted">
						{target.interface}
					</span>
				)}
			</span>
		);
		return (
			<div key={target.key}>
				{withRadios ? (
					// The URL stays outside the label: selecting it by hand must
					// not move the code.
					<label className="flex min-h-9 cursor-pointer items-center gap-2 pointer-coarse:min-h-11">
						<input
							type="radio"
							name={name}
							checked={target.key === checkedKey}
							onChange={() => onPick(target.key)}
							className="size-4 shrink-0 accent-th-accent"
						/>
						{title}
					</label>
				) : (
					title
				)}
				{/* As tall as the copy control's hit area, which reaches past its
				    box: shorter, that area would lie over the radio label above. */}
				<div
					className={`flex min-h-9 items-center gap-2 pointer-coarse:min-h-11 ${withRadios ? "pl-6" : ""}`}
				>
					<span className="min-w-0 flex-1 select-all font-mono text-sm text-th-text-primary">
						<BreakableUrl url={target.url} />
					</span>
					{renderCopy(target.url)}
				</div>
			</div>
		);
	});
	return withRadios ? (
		<div role="radiogroup" aria-label="QR code shows" className="space-y-3">
			{rows}
		</div>
	) : (
		<div className="space-y-3">{rows}</div>
	);
}

// No "[": an IPv6 literal does not match and is drawn unbroken, as a whole.
const URL_PARTS = /^([a-z][a-z\d+.-]*:\/\/)([^/:?#[\]]+)(:\d+)?(.*)$/i;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;

/**
 * The URL with a <wbr> at each place a line may break: after "://", before
 * each "." of a DNS name (the next line starts with "." and reads as a
 * continuation) and before the port's ":", so the port is never split. An
 * IPv4 literal stays whole — it is what people read and type. A segment still
 * wider than the line falls back to the root's overflow-wrap: anywhere, so the
 * URL is never cut. <wbr> is not text: selecting and copying are unaffected.
 * Not MarkdownContent's path breaking: those rules are for paths, and these
 * URLs have none (docs/connect-ui.md).
 */
function BreakableUrl({ url }: { url: string }) {
	const match = URL_PARTS.exec(url);
	if (!match) return url;
	const [, scheme, host, port, rest] = match;
	const hostParts = IPV4.test(host)
		? [host]
		: host.split(/(?=\.)/).filter((part) => part !== "");
	const segments = [scheme, ...hostParts, port, rest].filter(
		(segment): segment is string => !!segment,
	);
	return segments.flatMap((segment, i) =>
		// biome-ignore lint/suspicious/noArrayIndexKey: segments are fixed per URL
		i === 0 ? [segment] : [<wbr key={i} />, segment],
	);
}

/**
 * Drawn under the rows only when the remote URL is not being followed: a
 * remote row stays through a failure, since the URL it shows was right a
 * moment ago and may be the only route off this network — the line under it
 * says it may have changed (docs/connect-ui.md).
 */
function RemoteStatus({
	read,
	hasUrl,
	onRetry,
}: {
	read: RemoteUrlRead;
	hasUrl: boolean;
	onRetry: () => void;
}) {
	switch (read.kind) {
		case "following":
			return null;
		case "reading":
			return <ReadingLine>Checking the remote URL…</ReadingLine>;
		case "failed":
			return (
				<FailedLine onRetry={onRetry}>
					{hasUrl
						? `Couldn't keep the remote URL up to date: ${read.error}. It may have changed.`
						: `Couldn't check for a remote URL: ${read.error}`}
				</FailedLine>
			);
	}
}

function LanStatus({
	lan,
	onRetry,
}: {
	lan: ConnectPanelLan;
	onRetry: () => void;
}) {
	switch (lan.kind) {
		case "addresses":
			return null;
		case "reading":
			return <ReadingLine>Reading network addresses…</ReadingLine>;
		case "failed":
			return (
				<FailedLine onRetry={onRetry}>
					Couldn't read this machine's network addresses: {lan.error}
				</FailedLine>
			);
		case "dev":
			return (
				<p className={noteClass}>
					Local network links don't open the development build: Vite serves it
					on localhost only.
				</p>
			);
	}
}

function ReadingLine({ children }: { children: ReactNode }) {
	return (
		<div className={`flex min-h-11 items-center gap-2 ${noteClass}`}>
			<Spinner srText={null} />
			{children}
		</div>
	);
}

function FailedLine({
	onRetry,
	children,
}: {
	onRetry: () => void;
	children: ReactNode;
}) {
	// Remote and LAN can both fail at once: each Retry is described by its own
	// line, so the two read apart without changing the visible name.
	const reasonId = useId();
	return (
		<div className="flex flex-wrap items-center gap-x-2 gap-y-1">
			<p className="flex min-w-0 flex-1 items-start gap-2 text-sm text-th-text-secondary">
				{/* Inline rather than an icon component: shared's peer deps
				    are React/ReactDOM/Zustand only. */}
				<svg
					className="mt-0.5 h-4 w-4 shrink-0 text-th-warning"
					fill="none"
					stroke="currentColor"
					strokeWidth={2}
					strokeLinecap="round"
					strokeLinejoin="round"
					viewBox="0 0 24 24"
					aria-hidden="true"
				>
					<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3" />
					<path d="M12 9v4M12 17h.01" />
				</svg>
				<span id={reasonId} className="min-w-0 break-words">
					{children}
				</span>
			</p>
			<button
				type="button"
				onClick={onRetry}
				aria-describedby={reasonId}
				className={textButtonClass}
			>
				Retry
			</button>
		</div>
	);
}
