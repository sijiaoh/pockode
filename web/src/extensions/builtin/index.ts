import {
	AccountSection,
	AppearanceSection,
	CliSignInSection,
	CloudLinkSection,
	ConnectSection,
	PockodeSection,
	SessionSection,
	ThemeSection,
	WorktreeSection,
} from "../../components/Settings/sections";
import type { Extension } from "../../lib/extensions";
import { useWorktreeStore } from "../../lib/worktreeStore";

// Builtin sections use 0-99
const PRIORITY = {
	CONNECT: 5,
	APPEARANCE: 10,
	THEME: 20,
	WORKTREE: 30,
	SESSION: 40,
	CLI_SIGN_IN: 50,
	CLOUD_LINK: 60,
	POCKODE: 80,
	ACCOUNT: 90,
} as const;

export const id = "builtin";

export const activate: Extension["activate"] = (ctx) => {
	ctx.settings.register({
		id: "connect",
		label: "Connect",
		priority: PRIORITY.CONNECT,
		component: ConnectSection,
	});

	ctx.settings.register({
		id: "appearance",
		label: "Appearance",
		priority: PRIORITY.APPEARANCE,
		component: AppearanceSection,
	});

	ctx.settings.register({
		id: "theme",
		label: "Theme",
		priority: PRIORITY.THEME,
		component: ThemeSection,
	});

	ctx.settings.register({
		id: "worktree",
		label: "Worktree",
		priority: PRIORITY.WORKTREE,
		component: WorktreeSection,
		// Hidden rather than disabled outside a repository; the saved values stay.
		visibility: {
			get: () => useWorktreeStore.getState().isGitRepo === true,
			subscribe: useWorktreeStore.subscribe,
		},
	});

	ctx.settings.register({
		id: "session",
		label: "Session",
		priority: PRIORITY.SESSION,
		component: SessionSection,
	});

	ctx.settings.register({
		id: "cli-sign-in",
		label: "AI CLIs",
		priority: PRIORITY.CLI_SIGN_IN,
		component: CliSignInSection,
	});

	ctx.settings.register({
		id: "cloud-link",
		label: "Cloud",
		priority: PRIORITY.CLOUD_LINK,
		component: CloudLinkSection,
	});

	ctx.settings.register({
		id: "pockode",
		label: "Pockode",
		priority: PRIORITY.POCKODE,
		component: PockodeSection,
	});

	ctx.settings.register({
		id: "account",
		label: "Account",
		priority: PRIORITY.ACCOUNT,
		component: AccountSection,
	});
};
