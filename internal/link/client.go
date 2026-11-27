package link

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"rbm/internal/model"
)

func contextWith(ctx context.Context, body []byte) context.Context {
	return context.WithValue(ctx, bodyKey{}, body)
}

// Client is the server's connection to one player.
type Client struct {
	PlayerID string
	BaseURL  string // http://10.0.2.11:8710
	Key      []byte
	HTTP     *http.Client
	Now      func() time.Time

	mu      sync.Mutex
	counter int64
}

// NewClient makes a client. last is the last counter used with this player.
func NewClient(id, baseURL string, key []byte, last int64) *Client {
	return &Client{PlayerID: id, BaseURL: baseURL, Key: key, counter: last,
		HTTP: &http.Client{Timeout: 30 * time.Second}, Now: time.Now}
}

// Counter is the last counter used, to be saved between runs.
func (c *Client) Counter() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counter
}

// next returns a counter greater than any used before: the larger of the
// last one plus one and the current time in milliseconds. Restoring the
// server from an old backup therefore can't lock players out.
func (c *Client) next() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.Now().UnixMilli()
	if n <= c.counter {
		n = c.counter + 1
	}
	c.counter = n
	return n
}

// HTTPError is a non-success answer from a player.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("player answered %d: %s", e.Status, e.Body) }

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	path = ProtocolVersion + path
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	cnt := c.next()
	now := c.Now()
	req.Header.Set(HeaderPlayer, c.PlayerID)
	req.Header.Set(HeaderCounter, fmt.Sprint(cnt))
	req.Header.Set(HeaderTime, fmt.Sprint(now.UnixMilli()))
	req.Header.Set(HeaderSig, Sign(c.Key, method, req.URL.RequestURI(), cnt, time.UnixMilli(now.UnixMilli()), body))
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &HTTPError{Status: resp.StatusCode, Body: string(bytes.TrimSpace(b))}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Status asks the player for its state and measures the clock difference
// (player clock minus server clock, corrected by half the round trip).
func (c *Client) Status(ctx context.Context) (Status, time.Duration, error) {
	var st Status
	t0 := c.Now()
	err := c.do(ctx, "GET", "/status", nil, &st)
	t1 := c.Now()
	if err != nil {
		return st, 0, err
	}
	mid := t0.Add(t1.Sub(t0) / 2)
	return st, st.Time.Sub(mid), nil
}

func (c *Client) Log(ctx context.Context, after int64) ([]model.LogRecord, error) {
	var recs []model.LogRecord
	err := c.do(ctx, "GET", fmt.Sprintf("/log?after=%d", after), nil, &recs)
	return recs, err
}

func (c *Client) Ack(ctx context.Context, upto int64) error {
	return c.do(ctx, "POST", fmt.Sprintf("/log/ack?upto=%d", upto), nil, nil)
}

func (c *Client) AudioList(ctx context.Context) ([]string, error) {
	var have []string
	err := c.do(ctx, "GET", "/audio", nil, &have)
	return have, err
}

func (c *Client) PutAudio(ctx context.Context, sha string, data []byte) error {
	return c.do(ctx, "PUT", "/audio/"+sha, data, nil)
}

// PutPlan sends a bundle. A 409 means the player is missing audio.
func (c *Client) PutPlan(ctx context.Context, b *Bundle) error {
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	err = c.do(ctx, "PUT", "/plan", body, nil)
	if he, ok := err.(*HTTPError); ok && he.Status == 409 {
		return fmt.Errorf("%w: %s", ErrMissingAudio, he.Body)
	}
	return err
}

func (c *Client) PutRelay(ctx context.Context, r *Relay) error {
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return c.do(ctx, "PUT", "/relay", body, nil)
}
