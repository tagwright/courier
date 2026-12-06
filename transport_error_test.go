// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// deadAddr is a port nothing listens on, so a send to it fails in the
// transport, before any response.
const deadAddr = "127.0.0.1:1"

// secretSegment stands in for a token that rides in a URL path. It is made up.
const secretSegment = "fake-path-secret-7c1e"

// TestTransportErrorOmitsSecretURL proves that for each channel whose secret
// sits in the request URL, a transport failure names the host and the cause
// and does not carry the URL, so the secret does not reach the returned error
// or a caller's log.
func TestTransportErrorOmitsSecretURL(t *testing.T) {
	hookURL := "http://" + deadAddr + "/" + secretSegment
	resolveHook := func(name string) (string, error) {
		if name == "hook" {
			return hookURL, nil
		}
		return "", errUnknownSecret
	}
	resolveToken := func(name string) (string, error) {
		if name == "tok" {
			return secretSegment, nil
		}
		return "", errUnknownSecret
	}

	cases := []struct {
		name  string
		build func() (Backend, error)
	}{
		{"telegram", func() (Backend, error) {
			return newTelegramBackendFromSettings(map[string]string{
				"chat_id": "1", "token_secret": "tok", "api_base": "http://" + deadAddr,
			}, resolveToken)
		}},
		{"http url_secret", func() (Backend, error) {
			return newHTTPBackendFromSettings(map[string]string{
				"url_secret": "hook", "body_template": `{}`,
			}, resolveHook)
		}},
		{"webhook url_secret", func() (Backend, error) {
			return newWebhookBackendFromSettings(map[string]string{"url_secret": "hook"}, resolveHook)
		}},
		{"discord", func() (Backend, error) {
			return newDiscordBackendFromSettings(map[string]string{"webhook_secret": "hook"}, resolveHook)
		}},
		{"slack", func() (Backend, error) {
			return newSlackBackendFromSettings(map[string]string{"webhook_secret": "hook"}, resolveHook)
		}},
		{"mattermost", func() (Backend, error) {
			return newMattermostBackendFromSettings(map[string]string{"webhook_secret": "hook"}, resolveHook)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := tc.build()
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			err = b.Send(context.Background(), Notification{Title: "t", Body: "b"})
			if err == nil {
				t.Fatal("expected a transport error")
			}
			text := err.Error()
			if strings.Contains(text, secretSegment) {
				t.Errorf("error text carries the secret segment: %q", text)
			}
			if !strings.HasPrefix(text, "request to "+deadAddr+": ") {
				t.Errorf("error text = %q, want it to start with the host", text)
			}
			if !strings.Contains(text, "connection refused") {
				t.Errorf("error text = %q, want the cause kept", text)
			}
		})
	}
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

	b, err := newSlackBackendFromSettings(map[string]string{"webhook_secret": "hook"},
		func(string) (string, error) { return srv.URL + "/" + secretSegment, nil })
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	done := make(chan error, 1)
	go func() { done <- b.Send(ctx, Notification{Title: "t"}) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Send did not return after the context was canceled")
	}
}

// TestGatusSinkTransportText proves the settings sink's transport error reads
// "request to <host>: <cause>", with no quoted URL.
func TestGatusSinkTransportText(t *testing.T) {
	s, err := newGatusSinkFromSettings(map[string]string{
		"url": "http://" + deadAddr, "endpoint_key": "core_db",
	}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	err = s.Report(context.Background(), Health{OK: true})
	if err == nil {
		t.Fatal("expected a transport error")
	}
	text := err.Error()
	if !strings.HasPrefix(text, "request to "+deadAddr+": ") || strings.Contains(text, "core_db") || strings.Contains(text, `"http`) {
		t.Errorf("error text = %q, want host and cause only", text)
	}
}
