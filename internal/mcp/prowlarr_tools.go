package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prowlarr's tools (multi-app.md §5.2): its side of get_health, get_command,
// run_command and get_history, its section of get_overview, and six tools of
// its own. Indexer settings are never read into output and nothing is
// grabbed through Prowlarr (multi-app.md §6).
type prowlarrTools struct {
	c *prowlarr.Client
	// sonarr and radarr are the configured apps' clients (nil when off):
	// list_indexer_apps checks which indexers Prowlarr synced into them.
	sonarr       *sonarr.Client
	radarr       *radarr.Client
	apps         appSet
	log          *slog.Logger
	locks        *keyLocks
	responseWait time.Duration
	poll         time.Duration
	// bg is the context of a command awaited after its call returned.
	bg  context.Context
	now func() time.Time // nil: time.Now
}

// errProwlarrTodo marks a part that is not built yet.
var errProwlarrTodo = errors.New("prowlarr: not built yet")

// ProwlarrOverview is the Prowlarr section of get_overview.
type ProwlarrOverview struct {
	Status AppInfo     `json:"status"`
	Errors []PartError `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

// health is get_health for app prowlarr.
func (p *prowlarrTools) health(context.Context, *sdk.CallToolRequest, AppIn) (*sdk.CallToolResult, HealthOut, error) {
	return nil, HealthOut{}, errProwlarrTodo
}

// command is get_command for app prowlarr.
func (p *prowlarrTools) command(context.Context, *sdk.CallToolRequest, CommandIn) (*sdk.CallToolResult, CommandsOut, error) {
	return nil, CommandsOut{}, errProwlarrTodo
}

// history is get_history for app prowlarr.
func (p *prowlarrTools) history(context.Context, *sdk.CallToolRequest, HistoryIn) (*sdk.CallToolResult, HistoryOut, error) {
	return nil, HistoryOut{}, errProwlarrTodo
}

// runCommand is run_command for app prowlarr.
func (p *prowlarrTools) runCommand(context.Context, *sdk.CallToolRequest, RunCommandIn) (*sdk.CallToolResult, CommandState, error) {
	return nil, CommandState{}, errProwlarrTodo
}

// overview is the Prowlarr section of get_overview.
func (p *prowlarrTools) overview(context.Context) *ProwlarrOverview {
	return &ProwlarrOverview{}
}

// register registers Prowlarr's own tools: the four reads always;
// search_indexers and set_indexer_enabled when writes are on.
func (p *prowlarrTools) register(*sdk.Server, bool) {}
