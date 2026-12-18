package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Radarr's side of the shared write tools, and its own write tools
// (multi-app.md §5.2, §5.3). Each handler is the twin of its Sonarr one:
// the same preview-then-confirm flow, locks, limits and logging, checking
// radarr:write (radarr:delete for delete_movie).
type radarrWrites struct {
	c            *radarr.Client
	apps         appSet
	log          *slog.Logger
	locks        *keyLocks
	responseWait time.Duration
	poll         time.Duration
	// bg is the context of commands awaited after their call returned.
	bg context.Context
	// rel is the release_key cache of search_releases and grab_release.
	rel *releaseCache
}

// Radarr's commands have the fields of Sonarr's, so the waiting and lock
// helpers and commandState are shared: a radarr.Command converts with
// sonarr.Command(c).
func (w *radarrWrites) wt() waiter {
	return waiter{w.locks, w.responseWait, w.poll, w.bg, func(ctx context.Context, id int) (sonarr.Command, error) {
		c, err := w.c.CommandByID(ctx, id)
		return sonarr.Command(c), err
	}}
}

func (w *radarrWrites) await(ctx context.Context, started time.Time, cmd sonarr.Command) (sonarr.Command, bool) {
	return w.wt().await(ctx, started, cmd)
}
func (w *radarrWrites) tryLockAll(keys []string) (busyKey string, ok bool) {
	return w.wt().tryLockAll(keys)
}
func (w *radarrWrites) unlockAll(keys []string) { w.wt().unlockAll(keys) }
func (w *radarrWrites) release(key string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll([]string{key}, cmd, ended, log)
}
func (w *radarrWrites) releaseAll(keys []string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll(keys, cmd, ended, log)
}

// errRadarrTodo marks a handler that is not built yet.
var errRadarrTodo = errors.New("radarr: this write is not built yet")

func (w *radarrWrites) runCommand(context.Context, *sdk.CallToolRequest, RunCommandIn) (*sdk.CallToolResult, CommandState, error) {
	return nil, CommandState{}, errRadarrTodo
}

func (w *radarrWrites) manualImport(context.Context, *sdk.CallToolRequest, ManualImportIn) (*sdk.CallToolResult, ManualImportOut, error) {
	return nil, ManualImportOut{}, errRadarrTodo
}

func (w *radarrWrites) removeFromQueue(context.Context, *sdk.CallToolRequest, RemoveFromQueueIn) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
	return nil, RemoveFromQueueOut{}, errRadarrTodo
}

func (w *radarrWrites) markFailed(context.Context, *sdk.CallToolRequest, MarkFailedIn) (*sdk.CallToolResult, MarkFailedOut, error) {
	return nil, MarkFailedOut{}, errRadarrTodo
}

func (w *radarrWrites) removeBlocklist(context.Context, *sdk.CallToolRequest, RemoveBlocklistIn) (*sdk.CallToolResult, RemoveBlocklistOut, error) {
	return nil, RemoveBlocklistOut{}, errRadarrTodo
}
