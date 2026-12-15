import { create } from "zustand";
import type { CliAuthStatus } from "../types/cliAuth";
import type { CliQuota } from "../types/cliQuota";
import type { AgentType } from "../types/settings";
import { errorMessage } from "../utils/errorMessage";
import { AGENT_TYPES } from "./agentType";
import { useCliLoginStore } from "./cliLoginStore";
import { hasStoredProfiles, profileIdsOf, profileKey } from "./cliProfiles";
import { useWSStore } from "./wsStore";

/** One account's plan usage, as this page last read it. */
export interface CliQuotaRead {
	/**
	 * The newest read to land, replaced whole by the next one — an
	 * `unavailable` answer included. Absent until one has landed: the row
	 * draws a skeleton then, and keeps this while a re-read runs.
	 */
	quota?: CliQuota;
	/** When this page received `quota`, as an ISO string ("Updated 2m ago"). */
	receivedAt?: string;
	/** A read of this account is out. */
	reading: boolean;
	/**
	 * The email the account was signed in as when it was read. A sign-in read
	 * naming another one drops `quota`: it was another account's.
	 */
	email?: string;
}

interface CliQuotaState {
	/** Per CLI and profile ID (`DEFAULT_PROFILE_ID` for the default one). */
	reads: Partial<Record<AgentType, Record<string, CliQuotaRead>>>;
}

/**
 * The plan usage of every account Settings → AI CLIs shows
 * (docs/cli-quota-ui.md). A store, not the rows' state: the summary line and
 * the detail sheet show the same read, and a read the sheet's Refresh sent
 * outlives the sheet. Filled only while `followSignIns` runs — nothing outside
 * that section shows the quota, and a read starts a CLI on the server.
 */
export const useCliQuotaStore = create<CliQuotaState>(() => ({ reads: {} }));

export function useCliQuota(
	agent: AgentType,
	profileId: string,
): CliQuotaRead | undefined {
	return useCliQuotaStore((s) => s.reads[agent]?.[profileId]);
}

// Per CLI and profile, as cliLoginStore's inspections: only the newest read of
// an account lands.
const generations = new Map<string, number>();

function keyOf(agent: AgentType, profileId: string): string {
	return `${agent}\u0000${profileId}`;
}

function supersede(agent: AgentType, profileId: string): number {
	const key = keyOf(agent, profileId);
	const generation = (generations.get(key) ?? 0) + 1;
	generations.set(key, generation);
	return generation;
}

function setRead(
	agent: AgentType,
	profileId: string,
	read: CliQuotaRead | undefined,
) {
	useCliQuotaStore.setState((s) => {
		const forAgent = { ...s.reads[agent] };
		if (read) forAgent[profileId] = read;
		else delete forAgent[profileId];
		return { reads: { ...s.reads, [agent]: forAgent } };
	});
}

function heldRead(
	agent: AgentType,
	profileId: string,
): CliQuotaRead | undefined {
	return useCliQuotaStore.getState().reads[agent]?.[profileId];
}

/** Drops what was read of the account, and any read still out for it. */
function forget(agent: AgentType, profileId: string) {
	if (!heldRead(agent, profileId)) return;
	supersede(agent, profileId);
	setRead(agent, profileId, undefined);
}

/**
 * How long a quota read that landed answers for the account without starting
 * its CLI again (docs/cli-quota-ui.md, "How often"). A minute covers a phone
 * flicking between apps; the windows are hours to a week long, so a figure
 * this old is not misleading beside its "Updated" time.
 */
export const QUOTA_REUSE_MS = 60_000;

// Reads that landed at or before this are not reused: the section's Refresh
// asked for every account afresh.
let staleBefore = 0;

/**
 * Whether the account's held read can stand in for a new one. A failure never
 * does: it may have been passing — a sign-in that was running, a rate limit —
 * and showing it longer hides the figures the next read could give.
 */
function isFresh(held: CliQuotaRead | undefined): boolean {
	if (!held?.quota || !held.receivedAt) return false;
	if (held.quota.state === "unavailable") return false;
	const received = Date.parse(held.receivedAt);
	// A negative age is a device clock set back, not a read from the future:
	// without the floor the read would be reused until the clock caught up.
	const age = Date.now() - received;
	return received > staleBefore && age >= 0 && age < QUOTA_REUSE_MS;
}

/** States in which the account has no plan usage to show, whatever it had. */
const NOT_SIGNED_IN: readonly CliAuthStatus["state"][] = [
	"signed_out",
	"external",
	"not_installed",
];

type SignInReads = Map<
	string,
	{ agent: AgentType; status: CliAuthStatus; current: boolean }
>;

/**
 * Every sign-in read the store holds now, by where it is held: the current
 * account's status and each account's inspection.
 */
function signInReads(): SignInReads {
	const { statuses, inspections } = useCliLoginStore.getState();
	const reads: SignInReads = new Map();
	for (const agent of AGENT_TYPES) {
		const status = statuses[agent];
		if (status)
			reads.set(`status\u0000${agent}`, { agent, status, current: true });
		for (const [id, inspection] of Object.entries(inspections[agent] ?? {})) {
			reads.set(`inspection\u0000${keyOf(agent, id)}`, {
				agent,
				status: inspection.status,
				current: false,
			});
		}
	}
	return reads;
}

/**
 * The sign-in reads that landed since `previous`, as the rows show them. The
 * one-account card shows the current account's status; the several-account
 * list shows each account's inspection, and the current account's status
 * counts there only when it names another account than before — a switch,
 * which re-reads nothing else. Otherwise Refresh, which reads both, would
 * read that account's quota twice.
 */
function landedSince(previous: SignInReads, next: SignInReads) {
	const { profiles } = useCliLoginStore.getState();
	const landed = new Set<CliAuthStatus>();
	for (const [key, { agent, status, current }] of next) {
		const before = previous.get(key)?.status;
		if (before === status) continue;
		if (
			current &&
			hasStoredProfiles(profiles, agent) &&
			(!before ||
				profileKey(before.profile_id) === profileKey(status.profile_id))
		) {
			continue;
		}
		landed.add(status);
	}
	return landed;
}

/** What a sign-in read that just landed means for the account's quota. */
function followSignIn(status: CliAuthStatus) {
	const { agent } = status;
	const profileId = profileKey(status.profile_id);
	if (NOT_SIGNED_IN.includes(status.state)) {
		forget(agent, profileId);
		return;
	}
	if (status.state !== "signed_in") return;
	const email = status.account?.email;
	const held = heldRead(agent, profileId);
	if (held?.email && email && held.email !== email) {
		forget(agent, profileId);
	} else if (held?.reading) {
		// Already being read since the sign-in was last asked about: the read
		// out is as fresh.
		return;
	} else if (isFresh(held)) {
		return;
	}
	void cliQuotaActions.readQuota(agent, profileId, email);
}

function pruneRemoved() {
	const { profiles } = useCliLoginStore.getState();
	if (!profiles) return;
	const { reads } = useCliQuotaStore.getState();
	for (const agent of AGENT_TYPES) {
		const listed = new Set(profileIdsOf(profiles, agent));
		for (const id of Object.keys(reads[agent] ?? {})) {
			if (!listed.has(id)) forget(agent, id);
		}
	}
}

export const cliQuotaActions = {
	/**
	 * Reads one account's plan usage, naming the account so the answer cannot
	 * land on another after a switch. Never rejects: a failed request is
	 * `unavailable` with its reason. What was read before stays while it runs.
	 * Always starts a read, however recent the last one: the detail sheet's
	 * Refresh and Retry call it directly.
	 *
	 * @param email The account's email as its sign-in read last said, when
	 * known; otherwise the one held is kept.
	 */
	readQuota: async (
		agent: AgentType,
		profileId: string,
		email?: string,
	): Promise<void> => {
		const generation = supersede(agent, profileId);
		const isCurrent = () =>
			generations.get(keyOf(agent, profileId)) === generation;
		const held = heldRead(agent, profileId);
		const readEmail = email ?? held?.email;
		setRead(agent, profileId, { ...held, reading: true, email: readEmail });
		let quota: CliQuota;
		try {
			quota = await useWSStore
				.getState()
				.actions.cliQuotaRead(agent, profileId);
		} catch (err) {
			quota = { state: "unavailable", error: errorMessage(err) };
		}
		if (!isCurrent()) return;
		setRead(agent, profileId, {
			quota,
			receivedAt: new Date().toISOString(),
			reading: false,
			email: readEmail,
		});
	},

	/**
	 * Makes the next sign-in read of every account read its quota again, even
	 * one read moments ago. The section's Refresh calls it before re-reading
	 * the sign-ins; the page coming back into view does not.
	 */
	expireAll: (): void => {
		staleBefore = Date.now();
	},

	/**
	 * Reads each account's quota right after its sign-in reads *Signed in*,
	 * and drops it once the account reads signed out, external or not
	 * installed, or leaves the list (docs/cli-quota-ui.md, "When it is read").
	 * Every re-read of the sign-in — the page coming back, Refresh, a switch —
	 * so reads the quota again, unless what is held is under `QUOTA_REUSE_MS`
	 * old and Refresh has not expired it. For as long as Settings → AI CLIs is
	 * open; returns the function that stops it.
	 */
	followSignIns: (): (() => void) => {
		let previous = signInReads();
		let previousProfiles = useCliLoginStore.getState().profiles;
		return useCliLoginStore.subscribe((state) => {
			const next = signInReads();
			const landed = landedSince(previous, next);
			previous = next;
			for (const status of landed) followSignIn(status);
			if (state.profiles !== previousProfiles) {
				previousProfiles = state.profiles;
				pruneRemoved();
			}
		});
	},
};
