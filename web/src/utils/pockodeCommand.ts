/**
 * The name prefix the server claims for Pockode's own skills: a message
 * starting with `/` and this prefix is checked by the server before it is sent,
 * and refused when it names no skill. Keep in sync with `PockodePrefix` in
 * server/command/pockode.go.
 */
export const POCKODE_COMMAND_PREFIX = "pockode-";

/**
 * Whether a message invokes one of Pockode's skills — and so may be refused
 * before it reaches the agent, and only does so as the whole message. Whether
 * the name is a known skill is the server's to say.
 */
export function invokesPockodeSkill(content: string): boolean {
	return content.startsWith(`/${POCKODE_COMMAND_PREFIX}`);
}
