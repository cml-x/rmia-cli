// Package platform calls the API of RMIA Platform with the user's token.
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// TokenProvider gives a valid access token of the user.
type TokenProvider interface {
	AccessToken(ctx context.Context) (string, error)
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
	Tokens  TokenProvider
}

// APIError is an answer of the platform other than a success.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "the platform refused the session: run rmia login"
	case http.StatusForbidden:
		return "the platform refused: " + orElse(e.Message, "you lack the permission")
	}
	return fmt.Sprintf("the platform answered %d: %s", e.Status, orElse(e.Message, http.StatusText(e.Status)))
}

func orElse(message, fallback string) string {
	if message != "" {
		return message
	}
	return fallback
}

const maxAnswer = 4 << 20

func (c *Client) do(ctx context.Context, method, path string, header http.Header, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	token, err := c.Tokens.AccessToken(ctx)
	if err != nil {
		return err
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("the platform cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Message: messageOf(data)}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// The services answer {"Message": ...}; Fastify's own errors answer {"message": ...}.
func messageOf(data []byte) string {
	var answer struct {
		Message      string `json:"Message"`
		LowerMessage string `json:"message"`
	}
	if json.Unmarshal(data, &answer) != nil {
		return strings.TrimSpace(string(data))
	}
	return orElse(answer.Message, answer.LowerMessage)
}
