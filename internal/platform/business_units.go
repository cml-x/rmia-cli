package platform

import (
	"context"
	"net/http"

	"github.com/cml-x/rmia-cli/internal/config"
)

// BusinessUnits lists the business units of the user's organization, from Zitadel as the console
// does (a business unit is a Zitadel project). BaseURL of the client is the sign-in service.
func (c *Client) BusinessUnits(ctx context.Context) ([]config.Named, error) {
	var answer struct {
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	body := map[string]any{"query": map[string]any{"limit": 1000}}
	if err := c.do(ctx, http.MethodPost, "/management/v1/projects/_search", nil, body, &answer); err != nil {
		return nil, err
	}
	units := make([]config.Named, 0, len(answer.Result))
	for _, r := range answer.Result {
		units = append(units, config.Named{ID: r.ID, Name: r.Name})
	}
	return units, nil
}
