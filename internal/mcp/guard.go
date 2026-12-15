package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolDeadline is the time every tools/call has in all (design §5, D19),
// under the 90 s write timeout. A variable so tests can shrink it.
var ToolDeadline = 85 * time.Second

const timeoutMessage = "The call took too long and was stopped. A write may still be running in Sonarr: check with get_command or list_queue before trying again."

// toolErrorResult is the isError result the SDK builds from a tool's error:
// the {"error":{"code","message"}} text of toolError.
func toolErrorResult(e *toolError) *sdk.CallToolResult {
	var r sdk.CallToolResult
	r.SetError(e)
	return &r
}

// toolRecovery catches a panic in a tool, logs it with its stack at ERROR and
// answers it as the tool error "internal" (design §5, D19).
func toolRecovery(log *slog.Logger) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (res sdk.Result, err error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			defer func() {
				if p := recover(); p != nil {
					tool := ""
					if cp, ok := req.GetParams().(*sdk.CallToolParamsRaw); ok && cp != nil {
						tool = short(cp.Name)
					}
					log.Error("tool panicked", "tool", tool, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
					res, err = toolErrorResult(&toolError{CodeInternal, "Internal error."}), nil
				}
			}()
			return next(ctx, method, req)
		}
	}
}

// toolDeadline gives every tools/call ToolDeadline. A call that fails after
// the deadline passed is answered as the tool error "timeout"; a success that
// arrives just past it is passed through (design §5, D19).
func toolDeadline() sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			dctx, cancel := context.WithTimeout(ctx, ToolDeadline)
			defer cancel()
			res, err := next(dctx, method, req)
			if !errors.Is(dctx.Err(), context.DeadlineExceeded) {
				return res, err
			}
			if r, ok := res.(*sdk.CallToolResult); err == nil && ok && r != nil && !r.IsError {
				return res, nil
			}
			return toolErrorResult(&toolError{CodeTimeout, timeoutMessage}), nil
		}
	}
}
