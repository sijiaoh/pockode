/**
 * The `remote_url` namespace, as the pockode server and the cluster each serve
 * it for their own address through the relay. Shared so that both frontends
 * read the same shapes. The other side is server/ws's RemoteURL; the contract
 * is docs/code/websocket-rpc.md#following-the-remote-url.
 */

/**
 * What `remote_url.subscribe` replies with: the URL as it is now, `""` while
 * there is no remote access. Never absent.
 */
export interface RemoteUrlSubscribeResult {
	remote_url: string;
}

/**
 * The remote URL moved: renewing the relay credentials put the process on a
 * new subdomain, or remote access ended for good (empty). Carries the URL as it
 * is now, never a delta.
 */
export interface RemoteUrlChangedNotification extends RemoteUrlSubscribeResult {
	id: string;
}

/**
 * Whether the remote URL a frontend holds is being followed, as each
 * frontend's `useRemoteUrlSubscription` keeps it and `ConnectPanel` draws it.
 * Live state beside the URL, never a reason to drop it: after a failure the
 * URL auth (or the last snapshot) reported stays, since it is still the most
 * likely one to work — only whether it changed since is unknown.
 */
export type RemoteUrlRead =
	| { kind: "following" }
	| { kind: "reading" }
	| { kind: "failed"; error: string };
