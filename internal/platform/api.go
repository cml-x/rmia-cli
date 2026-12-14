package platform

import (
	"context"
	"mime"
	"net/http"
)

// Call sends a request to the API of the platform in a business unit, as the console does
// (header x-business-unit-id), and reads the JSON answer into out when it is not nil.
func (c *Client) Call(ctx context.Context, method, path, businessUnit string, in, out any) error {
	return c.do(ctx, method, path, businessHeader(businessUnit), in, out)
}

// Text reads a text answer, such as a file, with the name the platform gives it.
func (c *Client) Text(ctx context.Context, path, businessUnit string) (content, filename string, err error) {
	header := businessHeader(businessUnit)
	header.Set("Accept", "text/plain")
	data, answered, err := c.send(ctx, http.MethodGet, path, header, nil, maxAnswer)
	if err != nil {
		return "", "", err
	}
	if _, params, err := mime.ParseMediaType(answered.Get("Content-Disposition")); err == nil {
		filename = params["filename"]
	}
	return string(data), filename, nil
}

// Download reads a file of the platform as bytes, such as the archive of a repository, with the
// name the platform gives it.
func (c *Client) Download(ctx context.Context, path, businessUnit string) (data []byte, filename string, err error) {
	header := businessHeader(businessUnit)
	header.Set("Accept", "application/zip, application/octet-stream")
	data, answered, err := c.send(ctx, http.MethodGet, path, header, nil, maxArchive)
	if err != nil {
		return nil, "", err
	}
	if _, params, err := mime.ParseMediaType(answered.Get("Content-Disposition")); err == nil {
		filename = params["filename"]
	}
	return data, filename, nil
}

func businessHeader(businessUnit string) http.Header {
	header := http.Header{}
	if businessUnit != "" {
		header.Set("x-business-unit-id", businessUnit)
	}
	return header
}
