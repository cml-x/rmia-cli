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

// maxArchive bounds the archive of a repository.
const maxArchive = 512 << 20

func (c *Client) do(ctx context.Context, method, path string, header http.Header, in, out any) error {
	data, _, err := c.send(ctx, method, path, header, in, maxAnswer)
	if err != nil || out == nil || len(data) == 0 {
		return err
	}
	return json.Unmarshal(data, out)
}

// send makes the request with the user's token and gives the body and headers of a success.
func (c *Client) send(ctx context.Context, method, path string, header http.Header, in any, limit int64) ([]byte, http.Header, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(data)
	}
	address := strings.TrimRight(c.BaseURL, "/") + path
	// A page of the console, such as <console>/runtime/api/view, is reached by its full address.
	if strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		address = path
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, nil, err
	}
	token, err := c.Tokens.AccessToken(ctx)
	if err != nil {
		return nil, nil, err
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("the platform cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("the answer of the platform is larger than %d MiB", limit>>20)
	}
	if resp.StatusCode >= 300 {
		return nil, nil, &APIError{Status: resp.StatusCode, Message: messageOf(data)}
	}
	return data, resp.Header, nil
}

// The services answer {"Message": ...}; Fastify's own errors answer {"message": ...}; the
// project service answers {"success": false, "error": ...}, a text or what the Git provider said.
func messageOf(data []byte) string {
	var answer struct {
		Message      string          `json:"Message"`
		LowerMessage string          `json:"message"`
		Error        json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &answer) != nil {
		return strings.TrimSpace(string(data))
	}
	if message := orElse(answer.Message, answer.LowerMessage); message != "" {
		return message
	}
	var text string
	if json.Unmarshal(answer.Error, &text) == nil {
		return text
	}
	var nested struct {
		Message      string `json:"message"`
		UpperMessage string `json:"Message"`
	}
	if json.Unmarshal(answer.Error, &nested) == nil && orElse(nested.Message, nested.UpperMessage) != "" {
		return orElse(nested.Message, nested.UpperMessage)
	}
	return strings.TrimSpace(string(answer.Error))
}
