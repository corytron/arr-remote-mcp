package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/profilarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Profilarr's tools (multi-app.md §5.2): its part of get_health and
// get_overview, list_profile_databases, get_profilarr_job and the one
// write, sync_profile_database. Only Profilarr's public /api/v1 is used.
type profilarrTools struct {
	c     *profilarr.Client
	apps  appSet
	log   *slog.Logger
	locks *keyLocks
	// wait is how long sync_profile_database waits for its job
	// (multi-app.md §5.4, the waiting rule); poll is the time between reads.
	wait time.Duration
	poll time.Duration
	// bg is the context of a job watched after its call returned.
	bg context.Context
}

// errProfilarrTodo marks a part that is not built yet.
var errProfilarrTodo = errors.New("profilarr: not built yet")

// ProfilarrOverview is the Profilarr section of get_overview.
type ProfilarrOverview struct {
	Status AppInfo     `json:"status"`
	Errors []PartError `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

// health is get_health for app profilarr.
func (p *profilarrTools) health(context.Context, *sdk.CallToolRequest, AppIn) (*sdk.CallToolResult, HealthOut, error) {
	return nil, HealthOut{}, errProfilarrTodo
}

// overview is the Profilarr section of get_overview.
func (p *profilarrTools) overview(context.Context) *ProfilarrOverview {
	return &ProfilarrOverview{}
}

// register registers Profilarr's own tools: the two reads always, the
// write when writes are on.
func (p *profilarrTools) register(*sdk.Server, bool) {}
