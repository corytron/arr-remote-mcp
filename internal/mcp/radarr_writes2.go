package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Radarr's releases, monitoring and renames, and its own write tools:
// add_movie, edit_movie and delete_movie (multi-app.md §5.2).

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
