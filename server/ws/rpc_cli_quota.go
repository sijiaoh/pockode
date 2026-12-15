package ws

import (
	"context"

	"github.com/pockode/server/rpc"
	"github.com/sourcegraph/jsonrpc2"
)

// handleCLIQuotaRead reads one account's plan usage limits afresh. A read,
// never a subscription, for cli_auth.status's reason: the limits are spent
// wherever the account is used, mostly where this server cannot see.
func (h *rpcMethodHandler) handleCLIQuotaRead(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	var params rpc.CLIQuotaReadParams
	if err := unmarshalParams(req, &params); err != nil || params.Agent == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params: agent is required")
		return
	}

	quota, err := h.cliAuth.Quota(ctx, params.Agent, params.Selector())
	if err != nil {
		h.replyCLIAuthError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, rpc.CLIQuotaReadResult{Quota: quota}); err != nil {
		h.log.Error("failed to send cli quota read response", "error", err)
	}
}
