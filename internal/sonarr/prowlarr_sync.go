package sonarr

import (
	"context"
	"encoding/json"

	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
)

// ProwlarrIndexerIDs returns the Prowlarr indexer ids of the indexers that
// Prowlarr synced into this app (multi-app.md §5.2): it reads GET /indexer and,
// of each row's settings, only the entry named baseUrl. The address goes
// straight to prowlarr.IndexerIDFromSyncedURL, which keeps its number; the
// address itself is not stored, returned or logged. An indexer that did not
// come from Prowlarr has no such number and is left out. Not cached.
func (c *Client) ProwlarrIndexerIDs(ctx context.Context) ([]int, error) {
	var rows []struct {
		Fields []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"fields"`
	}
	if err := c.get(ctx, "/indexer", nil, &rows); err != nil {
		return nil, err
	}
	ids := []int{}
	for _, row := range rows {
		for _, f := range row.Fields {
			if f.Name != "baseUrl" {
				continue
			}
			var addr string
			if json.Unmarshal(f.Value, &addr) != nil {
				break
			}
			if id, ok := prowlarr.IndexerIDFromSyncedURL(addr); ok {
				ids = append(ids, id)
			}
			break
		}
	}
	return ids, nil
}
