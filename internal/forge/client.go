package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// apiClient reads JSON from the REST API of one code host instance: GitLab
// and Gitea/Forgejo. It sends the token only to that instance and follows
// no redirects, which could lead the token elsewhere.
type apiClient struct {
	name       string // "GitLab", for messages
	host       string
	base       string // the API root
	authPrefix string // put before the token in Authorization
	token      string
	login      string // how to get a token, for messages
	cache      Cache
	http       *http.Client
	userAgent  string
}

func newAPIClient(name, host, baseOverride, base, authPrefix, token, login string, cache Cache, hc *http.Client, ua string) apiClient {
	if b := strings.TrimSuffix(baseOverride, "/"); b != "" {
		base = b
	}
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if ua == "" {
		ua = "warum"
	}
	return apiClient{name: name, host: host, base: base, authPrefix: authPrefix, token: token, login: login,
		cache: cache, http: &client, userAgent: ua}
}

// getJSON fetches path, from the cache when fresh enough, and decodes it
// into out. With shortIfEmpty, an empty list is cached only briefly.
func (c *apiClient) getJSON(ctx context.Context, path string, maxAge time.Duration, shortIfEmpty bool, out any) error {
	key := c.base + path
	if c.cache != nil {
		if b, ok := c.cache.Get(key, maxAge); ok && json.Unmarshal(b, out) == nil {
			return nil
		}
		if shortIfEmpty {
			if b, ok := c.cache.Get(key+"#empty", ttlPullsEmpty); ok && json.Unmarshal(b, out) == nil {
				return nil
			}
		}
	}
	body, err := c.get(ctx, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s returned unexpected data for %s: %w", c.name, path, err)
	}
	if c.cache != nil {
		if shortIfEmpty && emptyList(body) {
			key += "#empty"
		}
		_ = c.cache.Put(key, body)
	}
	return nil
}

// getCached fetches path, cached for maxAge, without decoding it.
func (c *apiClient) getCached(ctx context.Context, path string, maxAge time.Duration) ([]byte, error) {
	key := c.base + path
	if c.cache != nil {
		if b, ok := c.cache.Get(key, maxAge); ok {
			return b, nil
		}
	}
	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	if c.cache != nil {
		_ = c.cache.Put(key, body)
	}
	return body, nil
}

func (c *apiClient) get(ctx context.Context, path string) ([]byte, error) {
	body, _, err := c.do(ctx, path)
	return body, err
}

// getList fetches one page of a list, uncached, and the list's total
// length if the host says it (X-Total-Count), else -1.
func (c *apiClient) getList(ctx context.Context, path string, out any) (int, error) {
	body, h, err := c.do(ctx, path)
	if err != nil {
		return 0, err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return 0, fmt.Errorf("%s returned unexpected data for %s: %w", c.name, path, err)
	}
	total, err := strconv.Atoi(h.Get("X-Total-Count"))
	if err != nil || total < 0 {
		total = -1
	}
	return total, nil
}

func (c *apiClient) do(ctx context.Context, path string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.token != "" {
		req.Header.Set("Authorization", c.authPrefix+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("%s at %s unreachable: %w", c.name, c.host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return body, resp.Header, nil
	}
	msg := errorMessage(body)
	switch resp.StatusCode {
	case http.StatusNotFound:
		if c.token == "" {
			return nil, nil, fmt.Errorf("%w (private repository? no %s token found: %s)", ErrNotFound, c.name, c.login)
		}
		return nil, nil, ErrNotFound
	case http.StatusUnauthorized:
		if c.token == "" {
			// gitlab.com shows merge request discussions only to signed-in
			// users, even on public projects.
			return nil, nil, fmt.Errorf("%s answers this only with a token: %s", c.name, c.login)
		}
		return nil, nil, fmt.Errorf("%s rejected the token (401); %s", c.name, c.login)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.StatusCode == http.StatusTooManyRequests || resp.Header.Get("RateLimit-Remaining") == "0" || resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, nil, fmt.Errorf("%s rate limit reached", c.name)
		}
		return nil, nil, fmt.Errorf("%s refused the request (%d): %s", c.name, resp.StatusCode, msg)
	case http.StatusAccepted:
		return nil, nil, errNotReady
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, nil, fmt.Errorf("%s answered with a redirect (%d); is %s a %s instance?", c.name, resp.StatusCode, c.host, c.name)
		}
		return nil, nil, fmt.Errorf("%s answered %d: %s", c.name, resp.StatusCode, msg)
	}
}

// emptyList reports whether body is an empty list: [], or a page of
// none ({"values": []}, Bitbucket's).
func emptyList(body []byte) bool {
	if strings.TrimSpace(string(body)) == "[]" {
		return true
	}
	var page struct {
		Values *[]json.RawMessage `json:"values"`
	}
	return json.Unmarshal(body, &page) == nil && page.Values != nil && len(*page.Values) == 0
}

// errNotReady means the host accepted the request but has no answer yet
// (202: Bitbucket is still indexing the repository).
var errNotReady = errors.New("not ready")

// errorMessage reads the message of an error answer: GitLab's and Gitea's
// {"message": "..."} or {"error": "..."}, Bitbucket's
// {"error": {"message": "..."}}.
func errorMessage(body []byte) string {
	var e struct {
		Message any `json:"message"`
		Error   any `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	if s, ok := e.Message.(string); ok {
		return s
	}
	switch v := e.Error.(type) {
	case string:
		return v
	case map[string]any:
		if s, ok := v["message"].(string); ok {
			return s
		}
	}
	return ""
}
