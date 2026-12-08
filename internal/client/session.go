package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type BootstrapOptions struct {
	Admin        Credentials
	Name         string
	Email        string
	SetupToken   string
	ReadyTimeout time.Duration
	DryRun       bool
}

type BootstrapResult struct {
	CreatedAdmin bool
	NeedsSetup   bool
	Version      string
}

func (c *Client) WaitReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	delay := time.Second
	for {
		resp, err := c.Raw(ctx, http.MethodGet, "/health", nil, nil, false)
		if err == nil && resp.Status == http.StatusOK {
			return nil
		}
		if time.Now().Add(delay).After(deadline) {
			if err != nil {
				return fmt.Errorf("server not ready: %w", err)
			}
			return fmt.Errorf("server not ready: health returned HTTP %d", resp.Status)
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
		if delay < 5*time.Second {
			delay += time.Second
		}
	}
}

func (c *Client) Bootstrap(ctx context.Context, opts BootstrapOptions) (BootstrapResult, error) {
	var result BootstrapResult
	c.SetCredentials(opts.Admin)
	if err := c.WaitReady(ctx, opts.ReadyTimeout); err != nil {
		return result, err
	}
	loginOptions, err := c.publicObject(ctx, "/auth/login-options")
	if err != nil {
		return result, err
	}
	if enabled, ok := loginOptions["passwordLoginEnabled"].(jsonv.Bool); ok && !bool(enabled) {
		return result, ErrLocalAuthDisabled
	}
	status, err := c.publicObject(ctx, "/auth/setup-status")
	if err != nil {
		return result, err
	}
	if needs, ok := status["needsSetup"].(jsonv.Bool); ok && bool(needs) {
		if opts.DryRun {
			result.NeedsSetup = true
			return result, nil
		}
		created, err := c.setup(ctx, opts)
		if err != nil {
			return result, err
		}
		result.CreatedAdmin = created
	}
	if !result.CreatedAdmin {
		if err := c.login(ctx); err != nil {
			return result, err
		}
	}
	info, err := c.JSON(ctx, http.MethodGet, "/app-info", nil)
	if err != nil {
		return result, fmt.Errorf("reading server version: %w", err)
	}
	if obj, ok := info.(jsonv.Object); ok {
		if v, ok := obj["version"].(jsonv.String); ok {
			result.Version = string(v)
		}
	}
	return result, nil
}

func (c *Client) publicObject(ctx context.Context, path string) (jsonv.Object, error) {
	resp, err := c.Raw(ctx, http.MethodGet, path, nil, nil, false)
	if err != nil {
		return nil, err
	}
	v, err := decodeResponse(http.MethodGet, path, resp)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(jsonv.Object)
	if !ok {
		return nil, fmt.Errorf("GET %s: unexpected response shape", path)
	}
	return obj, nil
}

func (c *Client) setup(ctx context.Context, opts BootstrapOptions) (bool, error) {
	if opts.SetupToken == "" || opts.Name == "" || opts.Email == "" {
		return false, errors.New("server needs first-run setup but server.setupToken, server.admin.name and server.admin.email are not all configured")
	}
	body := jsonv.Object{
		"username": jsonv.String(opts.Admin.Username),
		"name":     jsonv.String(opts.Name),
		"email":    jsonv.String(opts.Email),
		"password": jsonv.String(opts.Admin.Password),
	}
	resp, err := c.Raw(ctx, http.MethodPost, "/auth/setup", body, map[string]string{"X-Setup-Token": opts.SetupToken}, false)
	if err != nil {
		return false, err
	}
	switch resp.Status {
	case http.StatusConflict:
		return false, nil
	case http.StatusForbidden:
		return false, ErrSetupTokenRejected
	}
	if err := c.acceptAuth(resp, http.MethodPost, "/auth/setup"); err != nil {
		return false, err
	}
	c.log.Info("created first-run administrator", "username", opts.Admin.Username)
	return true, nil
}

func (c *Client) login(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginLocked(ctx)
}

func (c *Client) loginLocked(ctx context.Context) error {
	if c.creds.Username == "" || c.creds.Password == "" {
		return errors.New("admin credentials are not configured")
	}
	body := jsonv.Object{
		"username": jsonv.String(c.creds.Username),
		"password": jsonv.String(c.creds.Password),
	}
	resp, err := c.Raw(ctx, http.MethodPost, "/auth/login", body, nil, false)
	if err != nil {
		return err
	}
	if resp.Status == http.StatusUnauthorized {
		return ErrInvalidCredentials
	}
	return c.acceptAuthLocked(resp, http.MethodPost, "/auth/login")
}

func (c *Client) acceptAuth(resp *Response, method, path string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acceptAuthLocked(resp, method, path)
}

func (c *Client) acceptAuthLocked(resp *Response, method, path string) error {
	v, err := decodeResponse(method, path, resp)
	if err != nil {
		return err
	}
	obj, ok := v.(jsonv.Object)
	if !ok {
		return fmt.Errorf("%s %s: unexpected response shape", method, path)
	}
	token, ok := obj["accessToken"].(jsonv.String)
	if !ok || token == "" {
		return fmt.Errorf("%s %s: response carries no access token", method, path)
	}
	c.access = string(token)
	c.accessExp = time.Now().Add(10 * time.Minute)
	if exp, ok := obj["accessTokenExpiresAt"].(jsonv.String); ok {
		if parsed, err := time.Parse(time.RFC3339, string(exp)); err == nil {
			c.accessExp = parsed
		}
	}
	for _, cookie := range resp.Header.Values("Set-Cookie") {
		if value, found := strings.CutPrefix(cookie, "refresh_token="); found {
			if end := strings.IndexByte(value, ';'); end >= 0 {
				value = value[:end]
			}
			c.refresh = value
		}
	}
	c.loggedIn = true
	return nil
}

func (c *Client) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.access != "" && time.Until(c.accessExp) > time.Minute {
		return c.access, nil
	}
	if !c.loggedIn {
		return "", errors.New("not authenticated: bootstrap has not run")
	}
	if err := c.renewLocked(ctx); err != nil {
		return "", err
	}
	return c.access, nil
}

func (c *Client) renewLocked(ctx context.Context) error {
	if c.refresh != "" {
		resp, err := c.Raw(ctx, http.MethodPost, "/auth/refresh", nil, map[string]string{"Cookie": "refresh_token=" + c.refresh}, false)
		if err == nil && resp.Status == http.StatusOK {
			if err := c.acceptAuthLocked(resp, http.MethodPost, "/auth/refresh"); err == nil {
				return nil
			}
		}
		c.refresh = ""
	}
	return c.loginLocked(ctx)
}

func (c *Client) invalidate(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.access = ""
	return c.renewLocked(ctx)
}
