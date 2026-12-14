package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"

	"wisp/lib/wire"
)

// ErrCutShort is a watch's error when wispd's stream stopped before its
// end: wispd stopped or restarted. It is ErrUnavailable, so the caller
// reaches wispd again and reads again. Its words name no run, since the
// picker shows them.
var ErrCutShort = fmt.Errorf("%w: wispd's stream stopped before its end", ErrUnavailable)

// Watch is GET /v1/runs/{id}?watch: it calls each with every update of
// the run id names, by its qid or display id, in order, and returns the
// run's end. It has no budget: it waits as long as ctx does, and wispd's
// reply headers within CommandBudget. A stream that stops without an end
// is ErrCutShort; wispd going away is ErrDown; a refusal is its
// *wire.Error, and a 426 a *SkewError, as Do gives them.
func (c *Client) Watch(ctx context.Context, id string, each func(wire.RunUpdate)) (*wire.End, error) {
	resp, err := c.stream(ctx, wire.PathRun+url.PathEscape(id)+"?watch", "watching run "+id)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var u wire.RunUpdate
		if err := dec.Decode(&u); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, ErrCutShort
			}
			return nil, c.watchErr(ctx, err)
		}
		if u.End != nil {
			return u.End, nil
		}
		each(u)
	}
}

// stream opens a watch: GET path on a connection of its own, with no
// budget, and wispd's reply headers within CommandBudget. It gives the
// reply of a 2xx, whose body the caller closes. A 426 is a *SkewError;
// any other reply is its *wire.Error, or, with no JSON error, one that
// says what got which status; a transport error is watchErr's.
func (c *Client) stream(ctx context.Context, path, what string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://wispd"+path, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	h := &http.Client{Transport: &http.Transport{
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: CommandBudget,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", c.socket)
		},
	}}
	resp, err := h.Do(req)
	if err != nil {
		return nil, c.watchErr(ctx, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUpgradeRequired {
		return nil, c.skew(resp)
	}
	var we wire.Error
	data, _ := io.ReadAll(resp.Body)
	if json.Unmarshal(data, &we) != nil || we.Code == "" {
		we = wire.Error{Code: wire.CodeInternal, Message: fmt.Sprintf("%s: status %d", what, resp.StatusCode)}
	}
	return nil, &we
}

// watchErr is a watch's transport error: ctx's own when it has ended,
// else classified (a reply that stopped mid-line is wispd gone, ErrDown).
func (c *Client) watchErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return classify(err)
}
