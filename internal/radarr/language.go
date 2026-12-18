package radarr

import "context"

// Languages is GET /language, for the corrections of manual_import.
func (c *Client) Languages(ctx context.Context) ([]Language, error) {
	var out []Language
	err := c.getCached(ctx, CacheStatic, "/language", nil, &out)
	return out, err
}
