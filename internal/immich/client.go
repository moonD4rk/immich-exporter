// Package immich is a thin read-only client for the Immich REST API. Every
// request carries the x-api-key header; the database is never touched.
package immich

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Client talks to one Immich server's REST API under a base URL (including the
// /api prefix).
type Client struct {
	base      string
	token     string
	userAgent string
	hc        *http.Client
}

// New returns a Client for the given API base URL, API key, User-Agent, and HTTP
// client. The User-Agent lets Immich's logs tell the exporter's requests apart.
func New(base, token, userAgent string, hc *http.Client) *Client {
	own := *hc
	own.CheckRedirect = checkRedirect
	return &Client{base: strings.TrimRight(base, "/"), token: token, userAgent: userAgent, hc: &own}
}

// checkRedirect stops the API key from reaching another host, and a POST from arriving as a GET that Immich answers 404.
func checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0]
	target := req.URL.Scheme + "://" + req.URL.Host
	switch {
	case !strings.EqualFold(req.URL.Hostname(), first.URL.Hostname()):
		return fmt.Errorf("redirected to %s: the API key is not sent to another host, so the base URL must name Immich's own", target)
	case first.URL.Scheme == "https" && req.URL.Scheme != "https":
		return fmt.Errorf("redirected to %s: the API key is not sent from https to http", target)
	case req.Method != first.Method:
		return fmt.Errorf("redirected to %s as a %s: the base URL must be the address Immich answers on", target, req.Method)
	case len(via) >= 10:
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// APIError carries the HTTP status so callers can treat "expected" failures
// (403 on admin-only endpoints with a non-admin key, 404 on endpoints missing
// from older Immich versions) as soft rather than aborting the whole scrape.
type APIError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// StatusIs reports whether err is an APIError with any of the given HTTP codes.
func StatusIs(err error, codes ...int) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	return slices.Contains(codes, ae.Status)
}

// send returns the 200 response for the caller to read and close; any other status comes back as an APIError.
func (c *Client) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", c.token)
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if _, unknown := errors.AsType[x509.UnknownAuthorityError](err); unknown {
		return nil, fmt.Errorf("%w (SSL_CERT_FILE must name a readable PEM file with that authority's certificate)", err)
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, &APIError{method, path, resp.StatusCode, strings.TrimSpace(string(b))}
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.UnmarshalRead(resp.Body, out); err != nil {
		return unreadable(method, path, resp, err)
	}
	return nil
}

// unreadable names the usual reason for a page in place of JSON: Immich's web app answers whatever is outside /api.
func unreadable(method, path string, resp *http.Response, err error) error {
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return fmt.Errorf("%s %s: answered a web page, not JSON: does the base URL end in /api?", method, path)
	}
	return fmt.Errorf("%s %s: read the answer: %w", method, path, err)
}

// Each decodes the JSON array at path one element at a time, so a listing of the whole library never sits in memory.
func Each[T any](ctx context.Context, c *Client, path string, visit func(T)) error {
	resp, err := c.send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	dec := jsontext.NewDecoder(resp.Body)
	tok, err := dec.ReadToken()
	if err != nil {
		return unreadable(http.MethodGet, path, resp, err)
	}
	if tok.Kind() != jsontext.BeginArray.Kind() {
		return fmt.Errorf("GET %s: answered JSON %s, not an array", path, tok.Kind())
	}
	for dec.PeekKind() != jsontext.EndArray.Kind() {
		var v T
		err = json.UnmarshalDecode(dec, &v)
		if err != nil {
			return unreadable(http.MethodGet, path, resp, err)
		}
		visit(v)
	}
	if _, err = dec.ReadToken(); err != nil {
		return unreadable(http.MethodGet, path, resp, err)
	}
	return nil
}

// Get issues a GET and decodes the JSON response into out (nil to discard).
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// Post issues a JSON POST and decodes the response into out.
func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, body, out)
}

// StatTotal counts assets matching a StatisticsSearchDto filter via the cheap
// POST /search/statistics endpoint (returns only {total}). An empty body counts
// everything. Results are scoped to the API key owner's accessible assets.
func (c *Client) StatTotal(ctx context.Context, filter map[string]any) (float64, error) {
	var out struct {
		Total float64 `json:"total"`
	}
	if err := c.Post(ctx, "/search/statistics", filter, &out); err != nil {
		return 0, err
	}
	return out.Total, nil
}

// Suggest returns the distinct values for a search-suggestion type
// (country|state|city|camera-make|camera-model|camera-lens-model).
func (c *Client) Suggest(ctx context.Context, typ string) ([]string, error) {
	var out []string
	if err := c.Get(ctx, "/search/suggestions?type="+url.QueryEscape(typ), &out); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(v string) bool { return strings.TrimSpace(v) == "" }), nil
}
