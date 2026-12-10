package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aaronkyriesenbach/astrolabe/internal/jsonv"
)

const apiPrefix = "/api/v1"

var ErrInvalidCredentials = errors.New("login rejected: invalid credentials")

var ErrLocalAuthDisabled = errors.New("local password login is disabled on the server")

var ErrSetupTokenRejected = errors.New("setup token rejected by the server")

type Credentials struct {
	Username string
	Password string
}

type Response struct {
	Status int
	Body   []byte
	Header http.Header
}

type APIError struct {
	Status   int
	Method   string
	Path     string
	Messages []string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, strings.Join(e.Messages, "; "))
}

func IsStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

type Client struct {
	base string
	hc   *http.Client
	log  *slog.Logger

	mu        sync.Mutex
	access    string
	accessExp time.Time
	refresh   string
	creds     Credentials
	loggedIn  bool
}

func New(base string, hc *http.Client, log *slog.Logger) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: hc, log: log}
}

func (c *Client) SetCredentials(creds Credentials) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.creds = creds
}

func (c *Client) Raw(ctx context.Context, method, path string, body jsonv.Value, headers map[string]string, authed bool) (*Response, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		resp, err := c.once(ctx, method, path, body, headers, authed)
		if err != nil {
			lastErr = err
			if !isRetryableMethod(method) || attempt == 3 {
				return nil, err
			}
			if sleepErr := sleep(ctx, time.Duration(attempt+1)*time.Second); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		if resp.Status == http.StatusTooManyRequests {
			wait := retryAfter(resp.Header)
			c.log.Warn("rate limited by server", "path", path, "wait", wait.String())
			if err := sleep(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		if resp.Status == http.StatusBadGateway || resp.Status == http.StatusServiceUnavailable {
			lastErr = &APIError{Status: resp.Status, Method: method, Path: path, Messages: []string{"service unavailable"}}
			if !isRetryableMethod(method) || attempt == 3 {
				return resp, nil
			}
			if err := sleep(ctx, time.Duration(attempt+1)*time.Second); err != nil {
				return nil, err
			}
			continue
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s %s: retries exhausted", method, path)
	}
	return nil, lastErr
}

func isRetryableMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func retryAfter(h http.Header) time.Duration {
	for _, key := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		if v := h.Get(key); v != "" {
			if secs, err := strconv.Atoi(v); err == nil && secs > 0 && secs <= 120 {
				return time.Duration(secs) * time.Second
			}
		}
	}
	return 15 * time.Second
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) once(ctx context.Context, method, path string, body jsonv.Value, headers map[string]string, authed bool) (*Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(jsonv.Marshal(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+apiPrefix+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if authed {
		token, err := c.token(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	return &Response{Status: res.StatusCode, Body: data, Header: res.Header}, nil
}

func (c *Client) JSON(ctx context.Context, method, path string, body jsonv.Value) (jsonv.Value, error) {
	resp, err := c.Raw(ctx, method, path, body, nil, true)
	if err != nil {
		return nil, err
	}
	if resp.Status == http.StatusUnauthorized {
		if err := c.invalidate(ctx); err != nil {
			return nil, err
		}
		resp, err = c.Raw(ctx, method, path, body, nil, true)
		if err != nil {
			return nil, err
		}
	}
	return decodeResponse(method, path, resp)
}

func decodeResponse(method, path string, resp *Response) (jsonv.Value, error) {
	if resp.Status < 200 || resp.Status > 299 {
		return nil, newAPIError(method, path, resp)
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) == 0 {
		return jsonv.Null{}, nil
	}
	v, err := jsonv.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%s %s: decoding response: %w", method, path, err)
	}
	return v, nil
}

func newAPIError(method, path string, resp *Response) *APIError {
	apiErr := &APIError{Status: resp.Status, Method: method, Path: path}
	parsed, err := jsonv.Parse(bytes.TrimSpace(resp.Body))
	if err == nil {
		if obj, ok := parsed.(jsonv.Object); ok {
			switch m := obj["message"].(type) {
			case jsonv.String:
				apiErr.Messages = []string{string(m)}
			case jsonv.Array:
				for _, item := range m {
					if s, ok := item.(jsonv.String); ok {
						apiErr.Messages = append(apiErr.Messages, string(s))
					}
				}
			}
		}
	}
	if len(apiErr.Messages) == 0 {
		apiErr.Messages = []string{strings.TrimSpace(string(resp.Body))}
	}
	return apiErr
}

var unknownPropertyPattern = regexp.MustCompile(`^(?:(.+)\.)?property (\S+) should not exist$`)

func stripAt(root jsonv.Object, prefix string, key string) bool {
	var cur jsonv.Value = root
	if prefix != "" {
		for _, seg := range strings.Split(prefix, ".") {
			switch t := cur.(type) {
			case jsonv.Object:
				cur = t[seg]
			case jsonv.Array:
				idx, err := strconv.Atoi(seg)
				if err != nil || idx < 0 || idx >= len(t) {
					return false
				}
				cur = t[idx]
			default:
				return false
			}
		}
	}
	obj, ok := cur.(jsonv.Object)
	if !ok {
		return false
	}
	if _, present := obj[key]; !present {
		return false
	}
	delete(obj, key)
	return true
}

func (c *Client) JSONStrip(ctx context.Context, method, path string, body jsonv.Object) (jsonv.Value, []string, error) {
	send := jsonv.Clone(body).(jsonv.Object)
	var stripped []string
	for attempt := 0; attempt < 4; attempt++ {
		out, err := c.JSON(ctx, method, path, send)
		if err == nil {
			return out, stripped, nil
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
			return nil, stripped, err
		}
		removed := false
		for _, msg := range apiErr.Messages {
			if m := unknownPropertyPattern.FindStringSubmatch(msg); m != nil {
				if stripAt(send, m[1], m[2]) {
					name := m[2]
					if m[1] != "" {
						name = m[1] + "." + m[2]
					}
					stripped = append(stripped, name)
					removed = true
				}
			}
		}
		if !removed {
			return nil, stripped, err
		}
	}
	return nil, stripped, fmt.Errorf("%s %s: could not satisfy server whitelist", method, path)
}
