import { ChevronRight, RefreshCw } from "lucide-react";
import { useState } from "react";
import { getAgentLabel } from "../../../lib/agentType";
import {
	type CliQuotaRead,
	cliQuotaActions,
	useCliQuota,
} from "../../../lib/cliQuotaStore";
import {
	type QuotaWindow,
	quotaWindowName,
	type WorkspaceLimit,
} from "../../../types/cliQuota";
import type { AgentType } from "../../../types/settings";
import {
	formatQuotaPercent,
	formatResetTime,
	quotaLevel,
	quotaSummary,
	workspaceLimitWords,
} from "../../../utils/cliQuota";
import { formatRelativeDate } from "../../../utils/relativeTime";
import { usageFillClass } from "../../../utils/usageThreshold";
import {
	busyTextButtonClass,
	textButtonClass,
} from "../../CliLogin/loginParts";
import { Sheet, Spinner } from "../../ui";
import Skeleton from "../../ui/Skeleton";

interface Props {
	agent: AgentType;
	/** The account, as `profileKey` writes it. */
	profileId: string;
	/**
	 * The account's name where several rows could say the same thing; the
	 * one-account card names none.
	 */
	accountName?: string;
}

// Indented to the row's text, past its icon column (`w-4` and `gap-3`). The
// box is the same whether it holds the skeleton or the button, so the row does
// not change height when the read lands.
const lineBoxClass =
	"flex w-full items-center gap-1 min-h-9 pl-7 pointer-coarse:min-h-11";

/**
 * The plan-usage line under a signed-in account, opening the detail sheet
 * (docs/cli-quota-ui.md#the-summary-line). The caller draws it only while the
 * row reads *Signed in*: the store keeps a read through an update.
 */
export default function CliQuotaLine({ agent, profileId, accountName }: Props) {
	const read = useCliQuota(agent, profileId);
	const [open, setOpen] = useState(false);
	const quota = read?.quota;
	const title = accountName
		? `${getAgentLabel(agent)} · ${accountName}`
		: getAgentLabel(agent);

	return (
		<>
			{quota ? (
				<SummaryButton
					read={{ ...read, quota }}
					accountName={accountName}
					onOpen={() => setOpen(true)}
				/>
			) : (
				<div className={lineBoxClass}>
					<Skeleton
						className="my-0.5 h-3 w-32 max-w-full rounded"
						label={`Reading ${accountName ?? getAgentLabel(agent)} plan usage`}
					/>
				</div>
			)}
			{open && (
				<CliQuotaSheet
					title={title}
					agent={agent}
					profileId={profileId}
					read={read}
					onClose={() => setOpen(false)}
				/>
			)}
		</>
	);
}

function SummaryButton({
	read,
	accountName,
	onOpen,
}: {
	read: CliQuotaRead & { quota: NonNullable<CliQuotaRead["quota"]> };
	accountName?: string;
	onOpen: () => void;
}) {
	const { text, reached } = quotaSummary(read.quota);
	// Several rows can carry the same words, so the name says whose they are.
	const details = accountName
		? `${accountName} plan usage details`
		: "Plan usage details";
	return (
		<button
			type="button"
			onClick={onOpen}
			aria-label={`${text}, ${details}`}
			className={`${lineBoxClass} rounded-md text-left hover:bg-th-bg-tertiary focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent ${
				reached ? "text-th-error" : "text-th-text-muted"
			}`}
		>
			<span
				className="min-w-0 flex-1 truncate text-xs leading-4 tabular-nums"
				title={text}
			>
				{text}
			</span>
			<ChevronRight
				className="h-4 w-4 shrink-0 text-th-text-muted"
				aria-hidden="true"
			/>
		</button>
	);
}

/** The detail of one account's plan usage (docs/cli-quota-ui.md#the-detail-sheet). */
function CliQuotaSheet({
	title,
	agent,
	profileId,
	read,
	onClose,
}: {
	title: string;
	agent: AgentType;
	profileId: string;
	read: CliQuotaRead | undefined;
	onClose: () => void;
}) {
	const quota = read?.quota;
	const reading = !quota || !!read?.reading;
	const retry = quota?.state === "unavailable";
	const reread = () => void cliQuotaActions.readQuota(agent, profileId);

	return (
		<Sheet
			title={title}
			onClose={onClose}
			footer={
				<div className="flex w-full items-center justify-between gap-3">
					<p className="min-w-0 truncate text-xs text-th-text-muted">
						{read?.receivedAt &&
							`Updated ${formatRelativeDate(read.receivedAt)}`}
					</p>
					{reading ? (
						<span className={busyTextButtonClass} aria-disabled="true">
							<Spinner variant="current" srText={null} />
							{retry ? "Retry" : "Refresh"}
						</span>
					) : (
						<button type="button" onClick={reread} className={textButtonClass}>
							{!retry && <RefreshCw className="h-4 w-4" aria-hidden="true" />}
							{retry ? "Retry" : "Refresh"}
						</button>
					)}
				</div>
			}
		>
			<div className="space-y-4 p-4 text-sm">
				{quota?.state === "ok" && quota.workspace_limit && (
					<WorkspaceLimitBlock limit={quota.workspace_limit} />
				)}
				{!quota ? (
					<Skeleton
						className="h-12 w-full rounded"
						label="Reading plan usage"
					/>
				) : quota.state === "unavailable" ? (
					<div className="space-y-1">
						<p className="text-th-text-primary">Couldn't read usage limits</p>
						{quota.error && (
							<p className="break-words text-xs text-th-text-muted">
								{quota.error}
							</p>
						)}
					</div>
				) : quota.state === "not_applicable" ? (
					<p className="text-th-text-muted">
						This account has no plan usage limits to report.
					</p>
				) : (quota.windows ?? []).length === 0 ? (
					// Under a workspace limit, "none reported" would read as nothing
					// stopping the account.
					!quota.workspace_limit && (
						<p className="text-th-text-muted">No usage limits reported.</p>
					)
				) : (
					// The server's order is the identity: nothing promises two windows
					// never share a duration and a scope.
					quota.windows?.map((w, i) => (
						<WindowBlock
							// biome-ignore lint/suspicious/noArrayIndexKey: see above
							key={i}
							window={w}
						/>
					))
				)}
				{quota?.state === "ok" && quota.credits && (
					<div className="flex items-baseline justify-between gap-3">
						<span className="text-th-text-secondary">Credits</span>
						<span className="text-th-text-primary tabular-nums">
							{quota.credits.unlimited
								? "Unlimited"
								: (quota.credits.balance ?? "")}
						</span>
					</div>
				)}
			</div>
		</Sheet>
	);
}

/**
 * What stops the account as a whole, above the windows: no bar and no figure,
 * since Codex reports neither for it — only who can lift it.
 */
function WorkspaceLimitBlock({ limit }: { limit: WorkspaceLimit }) {
	const { title, advice } = workspaceLimitWords(limit);
	return (
		<div className="space-y-1">
			<p className="text-th-error">{title}</p>
			<p className="text-xs text-th-text-muted">{advice}</p>
		</div>
	);
}

// `quotaWindow`, not `window`: the DOM global is in scope.
function WindowBlock({ window: quotaWindow }: { window: QuotaWindow }) {
	const name = quotaWindowName(quotaWindow, "long");
	const percent = formatQuotaPercent(quotaWindow);
	const reset = formatResetTime(quotaWindow.resets_at);
	const resetWords = quotaWindow.reached
		? reset
			? `Limit reached · resets ${reset}`
			: "Limit reached"
		: reset
			? `Resets ${reset}`
			: undefined;
	const spoken = [
		`${percent} used`,
		quotaWindow.reached && "limit reached",
		reset && `resets ${reset}`,
	]
		.filter(Boolean)
		.join(", ");
	const used = quotaWindow.used_percent;

	return (
		<div>
			<div className="flex items-baseline justify-between gap-3">
				<span className="min-w-0 truncate text-th-text-secondary">{name}</span>
				<span className="text-th-text-primary tabular-nums">{percent}</span>
			</div>
			{/* The context bar's shape and reasoning (SessionUsageSection): the fill
			    saturates, while the range widens with an overshooting figure so
			    aria-valuenow never falls outside it. */}
			<div
				className="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-th-bg-tertiary"
				role="progressbar"
				aria-label={name}
				aria-valuemin={0}
				aria-valuemax={Math.max(100, used)}
				aria-valuenow={used}
				aria-valuetext={spoken}
			>
				<div
					className={`h-full rounded-full ${usageFillClass(quotaLevel(quotaWindow))}`}
					style={{ width: `${Math.min(100, Math.max(0, used))}%` }}
				/>
			</div>
			{resetWords && (
				<p
					className={`mt-1 text-xs tabular-nums ${
						quotaWindow.reached ? "text-th-error" : "text-th-text-muted"
					}`}
				>
					{resetWords}
				</p>
			)}
		</div>
	);
}
