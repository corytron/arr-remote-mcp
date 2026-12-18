package radarr

import "context"

// MediaManagement is the part of Radarr's media management settings that
// delete_movie reports: whether a recycle bin is set.
type MediaManagement struct {
	RecycleBin string `json:"recycleBin"`
}

// MediaManagementConfig is GET /config/mediamanagement.
func (c *Client) MediaManagementConfig(ctx context.Context) (MediaManagement, error) {
	var out MediaManagement
	err := c.get(ctx, "/config/mediamanagement", nil, &out)
	return out, err
}
