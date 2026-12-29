package adminclient

import (
	"context"
	"fmt"
	"net/http"
)

// Used puts an app or storage used on another computer in the history: kind
// is "app", "added" or "storage". The answer is for UseEnded.
func (c *Client) Used(ctx context.Context, kind, app, computer string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.call(ctx, http.MethodPost, "/admin/uses", map[string]string{"kind": kind, "app": app, "computer": computer}, &out)
	return out.ID, err
}

// UseEnded says the person has stopped using it.
func (c *Client) UseEnded(ctx context.Context, id int64) error {
	return c.call(ctx, http.MethodPost, fmt.Sprintf("/admin/uses/%d/end", id), nil, nil)
}
