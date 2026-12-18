package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/radarr"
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

func (w *radarrWrites) searchReleases(context.Context, *sdk.CallToolRequest, SearchReleasesIn) (*sdk.CallToolResult, SearchReleasesOut, error) {
	return nil, SearchReleasesOut{}, errRadarrTodo
}

func (w *radarrWrites) grabRelease(context.Context, *sdk.CallToolRequest, GrabReleaseIn) (*sdk.CallToolResult, GrabReleaseOut, error) {
	return nil, GrabReleaseOut{}, errRadarrTodo
}

func (w *radarrWrites) setMonitored(context.Context, *sdk.CallToolRequest, SetMonitoredIn) (*sdk.CallToolResult, SetMonitoredOut, error) {
	return nil, SetMonitoredOut{}, errRadarrTodo
}

func (w *radarrWrites) renameFiles(context.Context, *sdk.CallToolRequest, RenameFilesIn) (*sdk.CallToolResult, RenameFilesOut, error) {
	return nil, RenameFilesOut{}, errRadarrTodo
}

// registerMovieWrites registers Radarr's own write tools: add_movie and
// edit_movie when writes are on, delete_movie when deleting is on.
func (w *radarrWrites) registerMovieWrites(*sdk.Server, bool, bool) {}
