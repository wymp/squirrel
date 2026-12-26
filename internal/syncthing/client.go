package syncthing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to Syncthing's REST API with the API key.
type Client struct {
	URL    string // e.g. http://127.0.0.1:8384
	APIKey string
	HTTP   *http.Client
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("syncthing: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("syncthing: %s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// Healthy reports whether Syncthing answers.
func (c *Client) Healthy(ctx context.Context) bool {
	var h struct{ Status string }
	return c.do(ctx, http.MethodGet, "/rest/noauth/health", nil, &h) == nil && h.Status == "OK"
}

// Get reads a configuration section, e.g. "/rest/config/options", into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// Patch changes only the given fields of a configuration section.
func (c *Client) Patch(ctx context.Context, path string, fields map[string]any) error {
	return c.do(ctx, http.MethodPatch, path, fields, nil)
}

// DeviceID returns the running instance's device ID.
func (c *Client) DeviceID(ctx context.Context) (string, error) {
	var st struct {
		MyID string `json:"myID"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/system/status", nil, &st); err != nil {
		return "", err
	}
	return st.MyID, nil
}

// Folder is a configured folder.
type Folder struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Folders lists the configured folders.
func (c *Client) Folders(ctx context.Context) ([]Folder, error) {
	var f []Folder
	err := c.Get(ctx, "/rest/config/folders", &f)
	return f, err
}
