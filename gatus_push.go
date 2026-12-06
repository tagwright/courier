// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GatusPusherConfig configures a GatusPusher.
type GatusPusherConfig struct {
	// BaseURL is the Gatus base URL, http or https, with no query or fragment.
	// Trailing slashes are trimmed.
	BaseURL string
	// Client carries every push. It is required: a GatusPusher never uses
	// courier's own client, so the caller's timeout, transport and redirect
	// policy are the ones in force.
	Client *http.Client
	// Token returns the bearer token. It is called once per push. A returned
	// error or an empty token sends nothing.
	Token func() (string, error)
}

// GatusPusher pushes results to Gatus external endpoints, one key per call. It
// keeps no per-key state and is safe for concurrent use.
type GatusPusher struct {
	base   string
	client *http.Client
	token  func() (string, error)
}

// GatusResult is one result to push.
type GatusResult struct {
	Success bool
	// Error is sent as the error parameter whenever it is non-empty, whatever
	// Success is.
	Error string
	// Duration is sent as a Go duration string when HasDuration is true.
	Duration time.Duration
	// HasDuration false leaves the duration parameter out.
	HasDuration bool
}

// GatusResponse is a 2xx answer to a push.
type GatusResponse struct {
	StatusCode int
	// Body is the full response body as read, untrimmed.
	Body []byte
}

// HTTPStatusError is the error Push returns for a non-2xx answer. Error()
// reads "<host> returned status <n>: <body>", with the body trimmed and cut as
// the other channels' errors cut it. Body keeps every byte as read.
type HTTPStatusError struct {
	Host       string
	StatusCode int
	Body       []byte
}

// Error returns the status line text the other channels use for a non-2xx.
func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("%s returned status %d: %s", e.Host, e.StatusCode, truncateBody(e.Body))
}

// NewGatusPusher validates cfg and returns a pusher. It builds nothing and
// returns an error if the base URL, the client or the token function is
// missing or unusable.
func NewGatusPusher(cfg GatusPusherConfig) (*GatusPusher, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("gatus pusher: base URL is required")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("gatus pusher: base URL %q: %w", cfg.BaseURL, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("gatus pusher: base URL %q must be http or https with a host", cfg.BaseURL)
	}
	if u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(cfg.BaseURL, "?#") {
		return nil, fmt.Errorf("gatus pusher: base URL %q must not carry a query or fragment", cfg.BaseURL)
	}
	if cfg.Client == nil {
		return nil, errors.New("gatus pusher: an HTTP client is required")
	}
	if cfg.Token == nil {
		return nil, errors.New("gatus pusher: a token function is required")
	}
	return &GatusPusher{
		base:   strings.TrimRight(cfg.BaseURL, "/"),
		client: cfg.Client,
		token:  cfg.Token,
	}, nil
}

// Push POSTs r to the external endpoint named key:
//
//	POST <base>/api/v1/endpoints/<segment>/external?success=...[&error=...][&duration=...]
//
// with no body and an Authorization bearer header. A 2xx answer returns its
// status and full body. A non-2xx answer returns a zero GatusResponse and a
// *HTTPStatusError. A transport error returns "request to <host>: <err>" around
// the client's error, whose text holds the full URL with its query, and wraps
// it so errors.Is sees a context error. The token is never in an error text.
func (p *GatusPusher) Push(ctx context.Context, key string, r GatusResult) (GatusResponse, error) {
	if key == "" {
		return GatusResponse{}, errors.New("gatus push: empty endpoint key")
	}
	token, err := p.token()
	if err != nil {
		return GatusResponse{}, fmt.Errorf("resolving gatus token: %w", err)
	}
	if token == "" {
		return GatusResponse{}, errors.New("gatus token resolved to an empty value")
	}

	target := p.base + "/api/v1/endpoints/" + gatusKeySegment(key) + "/external?" + gatusPushQuery(r)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return GatusResponse{}, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := p.client.Do(req)
	if err != nil {
		return GatusResponse{}, fmt.Errorf("request to %s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return GatusResponse{}, fmt.Errorf("reading response from %s: %w", req.URL.Host, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GatusResponse{}, &HTTPStatusError{Host: req.URL.Host, StatusCode: resp.StatusCode, Body: body}
	}
	return GatusResponse{StatusCode: resp.StatusCode, Body: body}, nil
}

// gatusPushQuery builds the query in the order the Python pusher it replaces
// sent it: success, then error, then duration. url.Values.Encode would sort
// them. error is sent whenever it is non-empty and duration whenever
// HasDuration is set.
func gatusPushQuery(r GatusResult) string {
	var b strings.Builder
	if r.Success {
		b.WriteString("success=true")
	} else {
		b.WriteString("success=false")
	}
	if r.Error != "" {
		b.WriteString("&error=")
		b.WriteString(url.QueryEscape(r.Error))
	}
	if r.HasDuration {
		b.WriteString("&duration=")
		b.WriteString(url.QueryEscape(r.Duration.String()))
	}
	return b.String()
}
