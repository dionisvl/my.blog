// Package indexnow tells search engines that public pages changed, see https://www.indexnow.org/documentation.
package indexnow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// KeyPath is where the site serves the key.
const KeyPath = "/indexnow.txt"

const timeout = 10 * time.Second

type target struct{ endpoint, host string }

// Client sends change notices. A nil Client sends nothing.
type Client struct {
	key     string
	targets []target
	http    *http.Client
	log     *slog.Logger
}

// New returns a client for the site at host, or nil when the key or the host is empty. Yandex gets the www mirror,
// because the main host may be unreachable from Russia; the shared endpoint passes the main host to the other engines.
func New(key, host string, log *slog.Logger) *Client {
	if key == "" || host == "" {
		return nil
	}
	return &Client{
		key: key,
		targets: []target{
			{endpoint: "https://api.indexnow.org/indexnow", host: host},
			{endpoint: "https://yandex.com/indexnow", host: "www." + host},
		},
		http: &http.Client{Timeout: timeout},
		log:  log,
	}
}

// Notify announces site-relative paths in the background. A failure is only logged: the sitemap still lists the page.
func (c *Client) Notify(paths ...string) {
	if c == nil || len(paths) == 0 {
		return
	}
	for _, t := range c.targets {
		go func() {
			if err := c.send(context.Background(), t, paths); err != nil {
				c.log.Warn("indexnow notice failed", slog.String("host", t.host), slog.String("error", err.Error()))
			}
		}()
	}
}

func (c *Client) send(ctx context.Context, t target, paths []string) error {
	base := "https://" + t.host
	urls := make([]string, len(paths))
	for i, path := range paths {
		urls[i] = base + path
	}
	body, err := json.Marshal(map[string]any{"host": t.host, "key": c.key, "keyLocation": base + KeyPath, "urlList": urls})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
