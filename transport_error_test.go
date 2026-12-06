// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tagwright/courier"
)

// deadAddr is a port nothing listens on, so a send to it fails in the
// transport, before any response.
const deadAddr = "127.0.0.1:1"

// secretSegment stands in for a token that rides in a URL path. It is made up.
const secretSegment = "fake-path-secret-7c1e"

// secretResolver resolves the made-up secrets the transport-error tests use.
func secretResolver(hookURL string) courier.SecretResolver {
	return func(name string) (string, error) {
		switch name {
		case "hook":
			return hookURL, nil
		case "tok":
			return secretSegment, nil
		}
		return "", errors.New("unknown secret " + name)
	}
}

// sendOne builds a one-channel Beacon through the exported constructor and
// sends one notification through it.
func sendOne(t *testing.T, cc courier.ChannelConfig, resolve courier.SecretResolver, ctx context.Context) error {
	t.Helper()
	b, err := courier.New(courier.Config{Channels: []courier.ChannelConfig{cc}}, resolve)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return b.Notify(ctx, courier.Notification{Title: "t", Body: "b"})
}

// TestTransportErrorOmitsSecretURL proves that for each channel whose secret
// sits in the request URL, a transport failure names the host and the cause
// and does not carry the URL, so the secret does not reach the returned error
// or a caller's log. It also covers two causes a refused connection does not:
// a context deadline, and a redirect that leads to a dead port.
func TestTransportErrorOmitsSecretURL(t *testing.T) {
	resolve := secretResolver("http://" + deadAddr + "/" + secretSegment)

	cases := []struct {
		name string
		cc   courier.ChannelConfig
	}{
		{"telegram", courier.ChannelConfig{Type: "telegram", Settings: map[string]string{
			"chat_id": "1", "token_secret": "tok", "api_base": "http://" + deadAddr,
		}}},
		{"http url_secret", courier.ChannelConfig{Type: "http", Settings: map[string]string{
			"url_secret": "hook", "body_template": `{}`,
		}}},
		{"webhook url_secret", courier.ChannelConfig{Type: "webhook", Settings: map[string]string{"url_secret": "hook"}}},
		{"discord", courier.ChannelConfig{Type: "discord", Settings: map[string]string{"webhook_secret": "hook"}}},
		{"slack", courier.ChannelConfig{Type: "slack", Settings: map[string]string{"webhook_secret": "hook"}}},
		{"mattermost", courier.ChannelConfig{Type: "mattermost", Settings: map[string]string{"webhook_secret": "hook"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sendOne(t, tc.cc, resolve, context.Background())
			if err == nil {
				t.Fatal("expected a transport error")
			}
			text := err.Error()
			if strings.Contains(text, secretSegment) {
				t.Errorf("error text carries the secret segment: %q", text)
			}
			if !strings.Contains(text, "request to "+deadAddr+": ") {
				t.Errorf("error text = %q, want it to name the host", text)
			}
			if !strings.Contains(text, "connection refused") {
				t.Errorf("error text = %q, want the cause kept", text)
			}
		})
	}

	slack := courier.ChannelConfig{Type: "slack", Settings: map[string]string{"webhook_secret": "hook"}}

	t.Run("context deadline cause", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}))
		defer srv.Close()
		host := strings.TrimPrefix(srv.URL, "http://")
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		err := sendOne(t, slack, secretResolver(srv.URL+"/"+secretSegment), ctx)
		if err == nil {
			t.Fatal("expected a deadline error")
		}
		text := err.Error()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("errors.Is(err, context.DeadlineExceeded) = false for %q", text)
		}
		if !strings.Contains(text, host) {
			t.Errorf("error text = %q, want the host %q", text, host)
		}
		if strings.Contains(text, secretSegment) {
			t.Errorf("error text carries the secret segment: %q", text)
		}
	})

	t.Run("redirect to a dead port", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			http.Redirect(w, r, "http://"+deadAddr+"/"+secretSegment, http.StatusFound)
		}))
		defer srv.Close()
		host := strings.TrimPrefix(srv.URL, "http://")
		err := sendOne(t, slack, secretResolver(srv.URL+"/"+secretSegment), context.Background())
		if err == nil {
			t.Fatal("expected a transport error from the redirect")
		}
		text := err.Error()
		if !strings.Contains(text, host) {
			t.Errorf("error text = %q, want the host %q", text, host)
		}
		if strings.Contains(text, secretSegment) {
			t.Errorf("error text carries the secret segment: %q", text)
		}
	})
}

// TestTransportErrorKeepsCause proves the cause stays wrapped, so errors.Is on
// a context error holds through a channel's Send. It passed before the URL was
// dropped and must still pass after.
func TestTransportErrorKeepsCause(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer srv.Close()

	b, err := courier.New(courier.Config{Channels: []courier.ChannelConfig{
		{Type: "slack", Settings: map[string]string{"webhook_secret": "hook"}},
	}}, func(string) (string, error) { return srv.URL + "/" + secretSegment, nil })
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	done := make(chan error, 1)
	go func() { done <- b.Notify(ctx, courier.Notification{Title: "t"}) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Send did not return after the context was canceled")
	}
}

// TestGatusSinkTransportText proves the settings sink's transport error carries
// "request to <host>: <cause>", with no quoted URL.
func TestGatusSinkTransportText(t *testing.T) {
	b, err := courier.New(courier.Config{Telemetry: []courier.TelemetryConfig{
		{Type: "gatus", Settings: map[string]string{"url": "http://" + deadAddr, "endpoint_key": "core_db"}},
	}}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	err = b.Report(context.Background(), courier.Health{OK: true})
	if err == nil {
		t.Fatal("expected a transport error")
	}
	text := err.Error()
	if !strings.Contains(text, "request to "+deadAddr+": ") || strings.Contains(text, "core_db") || strings.Contains(text, `"http`) {
		t.Errorf("error text = %q, want host and cause only", text)
	}
}
