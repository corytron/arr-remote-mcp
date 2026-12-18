package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Bazarr's tools (multi-app.md §5.2): its part of get_health and
// get_overview, five read tools and three writes. Bazarr knows a series, an
// episode and a movie by Sonarr's and Radarr's ids, so its tools take
// series_id, episode_id and movie_id as those apps give them.
type bazarrTools struct {
	c     *bazarr.Client
	apps  appSet
	log   *slog.Logger
	locks *keyLocks
	// wait is the waiting rule of multi-app.md §5.4: how long a write waits
	// for Bazarr before it answers "queued".
	wait time.Duration
	// bg is the context of a write that outlives its call.
	bg  context.Context
	now func() time.Time // nil: time.Now
}

// errBazarrTodo marks a part that is not built yet.
var errBazarrTodo = errors.New("bazarr: not built yet")

// BazarrOverview is the Bazarr section of get_overview.
type BazarrOverview struct {
	Status AppInfo     `json:"status"`
	Errors []PartError `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

// health is get_health for app bazarr.
func (b *bazarrTools) health(context.Context, *sdk.CallToolRequest, AppIn) (*sdk.CallToolResult, HealthOut, error) {
	return nil, HealthOut{}, errBazarrTodo
}

// overview is the Bazarr section of get_overview.
func (b *bazarrTools) overview(context.Context) *BazarrOverview {
	return &BazarrOverview{}
}

// register registers Bazarr's own tools: the five reads always, the three
// writes when writes are on.
func (b *bazarrTools) register(*sdk.Server, bool) {}
