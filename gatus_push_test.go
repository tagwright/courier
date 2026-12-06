// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tagwright/courier"
)

// These tests drive the Gatus push through its exported API only: a pusher
// built with NewGatusPusher and called with Push, against local listeners that
// record the raw request target, the method, the headers and the body.

const pushToken = "push-tok"

func okToken() (string, error) { return pushToken, nil }

func newPusher(t *testing.T, base string) *courier.GatusPusher {
	t.Helper()
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: base, Client: http.DefaultClient, Token: okToken})
	if err != nil {
		t.Fatalf("NewGatusPusher(%q): %v", base, err)
	}
	return p
}

func TestNewGatusPusherConfig(t *testing.T) {
	client := &http.Client{}
	tok := func() (string, error) { return "t", nil }
	cases := []struct {
		name string
		cfg  courier.GatusPusherConfig
		want string // exact error text, empty for a valid config
	}{
		{"valid", courier.GatusPusherConfig{BaseURL: "http://gatus:8080", Client: client, Token: tok}, ""},
		{"valid https with trailing slashes", courier.GatusPusherConfig{BaseURL: "https://g.example/", Client: client, Token: tok}, ""},
		{"no base", courier.GatusPusherConfig{Client: client, Token: tok}, "gatus pusher: base URL is required"},
		{"unparsable", courier.GatusPusherConfig{BaseURL: "http://a b/", Client: client, Token: tok},
			`gatus pusher: base URL "http://a b/": parse "http://a b/": invalid character " " in host name`},
		{"ftp", courier.GatusPusherConfig{BaseURL: "ftp://gatus", Client: client, Token: tok},
			`gatus pusher: base URL "ftp://gatus" must be http or https with a host`},
		{"no scheme", courier.GatusPusherConfig{BaseURL: "gatus:8080", Client: client, Token: tok},
			`gatus pusher: base URL "gatus:8080" must be http or https with a host`},
		{"no host", courier.GatusPusherConfig{BaseURL: "http://", Client: client, Token: tok},
			`gatus pusher: base URL "http://" must be http or https with a host`},
		{"query", courier.GatusPusherConfig{BaseURL: "http://gatus?x=1", Client: client, Token: tok},
			`gatus pusher: base URL "http://gatus?x=1" must not carry a query or fragment`},
		{"empty query mark", courier.GatusPusherConfig{BaseURL: "http://gatus/?", Client: client, Token: tok},
			`gatus pusher: base URL "http://gatus/?" must not carry a query or fragment`},
		{"fragment", courier.GatusPusherConfig{BaseURL: "http://gatus/#top", Client: client, Token: tok},
			`gatus pusher: base URL "http://gatus/#top" must not carry a query or fragment`},
		{"no client", courier.GatusPusherConfig{BaseURL: "http://gatus", Token: tok}, "gatus pusher: an HTTP client is required"},
		{"no token", courier.GatusPusherConfig{BaseURL: "http://gatus", Client: client}, "gatus pusher: a token function is required"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := courier.NewGatusPusher(c.cfg)
			if c.want == "" {
				if err != nil || p == nil {
					t.Fatalf("got (%v, %v), want a pusher", p, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("got a pusher, want error %q", c.want)
			}
			if p != nil {
				t.Errorf("built a pusher alongside the error")
			}
			if err.Error() != c.want {
				t.Errorf("error = %q, want %q", err.Error(), c.want)
			}
		})
	}
}

func TestGatusPushTrimsBaseSlashes(t *testing.T) {
	c := newRawCatcher(t, http.StatusOK, "")
	p := newPusher(t, c.srv.URL+"//")
	if _, err := p.Push(context.Background(), "core_web", courier.GatusResult{Success: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := c.only(t).RequestURI, "/api/v1/endpoints/core_web/external?success=true"; got != want {
		t.Errorf("RequestURI = %q, want %q", got, want)
	}
}

func TestGatusPushRequest(t *testing.T) {
	errs := []struct{ name, text, enc string }{
		{"empty", "", ""},
		{"ascii", "exit code 1", "exit+code+1"},
		{"spaces", "  two  spaces ", "++two++spaces+"},
		{"ampersand", "a&b=c", "a%26b%3Dc"},
		{"percent", "100% done %41", "100%25+done+%2541"},
		{"plus", "1+1", "1%2B1"},
		{"non-ascii", "café ✓", "caf%C3%A9+%E2%9C%93"},
	}
	durs := []struct {
		name string
		has  bool
		d    time.Duration
		enc  string
	}{
		{"absent", false, 5 * time.Second, ""},
		{"zero", true, 0, "0s"},
		{"250ms", true, 250 * time.Millisecond, "250ms"},
		{"1.5s", true, 1500 * time.Millisecond, "1.5s"},
		{"1m0.001s", true, time.Minute + time.Millisecond, "1m0.001s"},
	}
	for _, success := range []bool{true, false} {
		for _, e := range errs {
			for _, d := range durs {
				name := fmt.Sprintf("success=%v/error=%s/duration=%s", success, e.name, d.name)
				t.Run(name, func(t *testing.T) {
					c := newRawCatcher(t, http.StatusOK, "")
					p := newPusher(t, c.srv.URL)
					_, err := p.Push(context.Background(), "core_web", courier.GatusResult{
						Success: success, Error: e.text, Duration: d.d, HasDuration: d.has})
					if err != nil {
						t.Fatal(err)
					}
					want := "success=" + fmt.Sprint(success)
					if e.enc != "" {
						want += "&error=" + e.enc
					}
					if d.has {
						want += "&duration=" + d.enc
					}
					got := c.only(t)
					if got.Method != http.MethodPost {
						t.Errorf("method = %q, want POST", got.Method)
					}
					if wantURI := "/api/v1/endpoints/core_web/external?" + want; got.RequestURI != wantURI {
						t.Errorf("RequestURI = %q, want %q", got.RequestURI, wantURI)
					}
					if got.Authorization == nil || *got.Authorization != "Bearer "+pushToken {
						t.Errorf("Authorization = %v, want Bearer %s", got.Authorization, pushToken)
					}
					if got.ContentTypePresent || got.Body != "" {
						t.Errorf("request carries a body or Content-Type: %+v", got)
					}
				})
			}
		}
	}
}

// TestGatusPushSendsOnlyAuthorization pins the header set: courier adds the
// bearer token and nothing of its own beyond what the Go client adds.
func TestGatusPushSendsOnlyAuthorization(t *testing.T) {
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = r.Header.Clone() }))
	defer srv.Close()
	if _, err := newPusher(t, srv.URL).Push(context.Background(), "k", courier.GatusResult{Success: true}); err != nil {
		t.Fatal(err)
	}
	for name := range seen {
		switch name {
		case "Authorization", "User-Agent", "Accept-Encoding", "Content-Length":
		default:
			t.Errorf("unexpected request header %q", name)
		}
	}
	if seen.Get("Authorization") != "Bearer "+pushToken {
		t.Errorf("Authorization = %q", seen.Get("Authorization"))
	}
}

type keyVec struct {
	Key           string `json:"gatus_key"`
	RequestTarget string `json:"request_target"`
}

func loadPushVectors(t *testing.T) []keyVec {
	t.Helper()
	raw, err := os.ReadFile("testdata/gatus_keys_v5.36.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Vectors []keyVec `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Vectors) != 77 {
		t.Fatalf("%d vectors, want 77", len(f.Vectors))
	}
	return f.Vectors
}

// TestGatusPushVectors sends each of the 77 recorded keys with success=true
// and nothing else, and reads the raw request target the listener received.
// It equals the vector's target for 76 of them. k017 differs, since the
// recorded form split the URL at its '?'.
func TestGatusPushVectors(t *testing.T) {
	const k017 = "/api/v1/endpoints/k017_a%3Fb/external?success=true"
	seen017 := 0
	for _, v := range loadPushVectors(t) {
		want := v.RequestTarget
		if v.Key == "k017_a?b" {
			want = k017
			seen017++
		}
		c := newRawCatcher(t, http.StatusOK, "")
		if _, err := newPusher(t, c.srv.URL).Push(context.Background(), v.Key, courier.GatusResult{Success: true}); err != nil {
			t.Errorf("key %q: %v", v.Key, err)
			continue
		}
		if got := c.only(t).RequestURI; got != want {
			t.Errorf("key %q: RequestURI = %q, want %q", v.Key, got, want)
		}
	}
	if seen017 != 1 {
		t.Fatalf("k017 seen %d times", seen017)
	}
}

// TestGatusPushSegmentSurvivesURLParse checks the key segment reaches the
// listener byte for byte: url.Parse keeps it as RawPath, so the client writes
// it in the request line instead of re-encoding the decoded path. The keys are
// the ones a decoded-path build would change.
func TestGatusPushSegmentSurvivesURLParse(t *testing.T) {
	cases := []struct{ key, seg string }{
		{"a%2fb", "a%2Fb"},
		{"a%3Fb", "a%3Fb"},
		{"a?b", "a%3Fb"},
		{"a#b", "a%23b"},
		{"a/b", "a%2Fb"},
		{"a b", "a%20b"},
		{"a%41b", "aAb"},
		{"100%", "100%25"},
		{"db-(primary)", "db-(primary)"},
		{"café", "caf%C3%A9"},
		{"a;b!c'd*e", "a;b!c'd*e"},
	}
	for _, c := range cases {
		srv := newRawCatcher(t, http.StatusOK, "")
		if _, err := newPusher(t, srv.srv.URL).Push(context.Background(), c.key, courier.GatusResult{Success: true}); err != nil {
			t.Fatalf("key %q: %v", c.key, err)
		}
		want := "/api/v1/endpoints/" + c.seg + "/external?success=true"
		if got := srv.only(t).RequestURI; got != want {
			t.Errorf("key %q: RequestURI = %q, want %q", c.key, got, want)
		}
	}
}

func TestGatusPushSendsNothing(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		token func() (string, error)
		want  string
	}{
		{"empty key", "", okToken, "gatus push: empty endpoint key"},
		{"token error", "k", func() (string, error) { return "", errors.New("vault sealed") }, "resolving gatus token: vault sealed"},
		{"empty token", "k", func() (string, error) { return "", nil }, "gatus token resolved to an empty value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := newRawCatcher(t, http.StatusOK, "")
			p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: srv.srv.URL, Client: http.DefaultClient, Token: c.token})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := p.Push(context.Background(), c.key, courier.GatusResult{Success: true})
			if err == nil || err.Error() != c.want {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if resp.StatusCode != 0 || resp.Body != nil {
				t.Errorf("response alongside the error: %+v", resp)
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if len(srv.reqs) != 0 {
				t.Errorf("listener saw %d requests, want none", len(srv.reqs))
			}
		})
	}
}

func TestGatusPushTokenCalledOncePerPush(t *testing.T) {
	var calls atomic.Int32
	c := newRawCatcher(t, http.StatusOK, "")
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: c.srv.URL, Client: http.DefaultClient,
		Token: func() (string, error) { calls.Add(1); return pushToken, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := p.Push(context.Background(), "k", courier.GatusResult{Success: true}); err != nil {
			t.Fatal(err)
		}
		if got := int(calls.Load()); got != i {
			t.Fatalf("after %d pushes the token function ran %d times", i, got)
		}
	}
}

func TestGatusPush2xxSurfacesItsStatus(t *testing.T) {
	for _, status := range []int{200, 201, 202, 204} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			body := "accepted"
			if status == 204 {
				body = ""
			}
			c := newRawCatcher(t, status, body)
			resp, err := newPusher(t, c.srv.URL).Push(context.Background(), "k", courier.GatusResult{Success: true})
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != status {
				t.Errorf("StatusCode = %d, want %d", resp.StatusCode, status)
			}
			if string(resp.Body) != body {
				t.Errorf("Body = %q, want %q", resp.Body, body)
			}
		})
	}
}

func TestGatusPushNon2xxIsAStatusError(t *testing.T) {
	for _, status := range []int{400, 401, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := newRawCatcher(t, status, "the gatus body")
			resp, err := newPusher(t, c.srv.URL).Push(context.Background(), "k", courier.GatusResult{Success: true})
			var se *courier.HTTPStatusError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want *HTTPStatusError", err)
			}
			if resp.StatusCode != 0 || resp.Body != nil {
				t.Errorf("non-zero response alongside an error: %+v", resp)
			}
			host := strings.TrimPrefix(c.srv.URL, "http://")
			if se.StatusCode != status || string(se.Body) != "the gatus body" || se.Host != host {
				t.Errorf("error = %+v, want status %d, body and host %q", se, status, host)
			}
			if want := fmt.Sprintf("%s returned status %d: the gatus body", host, status); err.Error() != want {
				t.Errorf("Error() = %q, want %q", err.Error(), want)
			}
		})
	}
}

// TestGatusPushLongBodyKeepsRawBody serves a 600 byte body with leading and
// trailing space. The error text trims and cuts it as the other channels do,
// and Body keeps every byte.
func TestGatusPushLongBodyKeepsRawBody(t *testing.T) {
	raw := "  \n" + strings.Repeat("x", 600) + "\t \n"
	c := newRawCatcher(t, http.StatusInternalServerError, raw)
	_, err := newPusher(t, c.srv.URL).Push(context.Background(), "k", courier.GatusResult{Success: true})
	var se *courier.HTTPStatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v", err)
	}
	if string(se.Body) != raw {
		t.Errorf("Body is %d bytes, want the raw %d", len(se.Body), len(raw))
	}
	want := fmt.Sprintf("%s returned status 500: %s...(truncated)", se.Host, strings.Repeat("x", 512))
	if err.Error() != want {
		t.Errorf("Error() = %q, want the 512 byte cut", err.Error())
	}
}

func TestGatusPushRefusedConnectionHoldsURLNotToken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	p := newPusher(t, "http://"+addr)
	resp, err := p.Push(context.Background(), "core_db", courier.GatusResult{Error: "drift"})
	if err == nil {
		t.Fatal("push to a closed port returned nil")
	}
	if resp.StatusCode != 0 {
		t.Errorf("response alongside an error: %+v", resp)
	}
	for _, want := range []string{"request to " + addr + ": ", "error=drift", "core_db", "/api/v1/endpoints/core_db/external?success=false&error=drift"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), pushToken) {
		t.Errorf("error holds the token: %q", err)
	}
}

type countingTripper struct {
	n    atomic.Int32
	next http.RoundTripper
}

func (c *countingTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.next.RoundTrip(r)
}

// TestGatusPushUsesTheSuppliedClient proves every push goes through the
// caller's client: its RoundTripper sees each one, and a 100 ms timeout on it
// ends a push the listener holds for 2 s well inside the package client's 10 s.
func TestGatusPushUsesTheSuppliedClient(t *testing.T) {
	c := newRawCatcher(t, http.StatusOK, "")
	ct := &countingTripper{next: http.DefaultTransport}
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: c.srv.URL, Client: &http.Client{Transport: ct}, Token: okToken})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := p.Push(context.Background(), "k", courier.GatusResult{Success: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got := ct.n.Load(); got != 3 {
		t.Fatalf("the supplied client carried %d of 3 pushes", got)
	}
}

// holdingListener answers only when released, or when the request goes away.
func holdingListener(t *testing.T, started chan<- struct{}) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	return srv
}

func TestGatusPushClientTimeoutBoundsThePush(t *testing.T) {
	srv := holdingListener(t, nil)
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: srv.URL,
		Client: &http.Client{Timeout: 100 * time.Millisecond}, Token: okToken})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	resp, err := p.Push(context.Background(), "k", courier.GatusResult{Success: true})
	if err == nil {
		t.Fatal("a push held past the client timeout returned nil")
	}
	if resp.StatusCode != 0 {
		t.Errorf("response alongside an error: %+v", resp)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the push took %v, want under 1s", d)
	}
	if !strings.Contains(err.Error(), "request to ") {
		t.Errorf("error = %q", err)
	}
}

func TestGatusPushContextCancelled(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		c := newRawCatcher(t, http.StatusOK, "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := newPusher(t, c.srv.URL).Push(ctx, "k", courier.GatusResult{Success: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want errors.Is context.Canceled", err)
		}
	})
	t.Run("during", func(t *testing.T) {
		started := make(chan struct{}, 1)
		srv := holdingListener(t, started)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { <-started; cancel() }()
		_, err := newPusher(t, srv.URL).Push(ctx, "k", courier.GatusResult{Success: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want errors.Is context.Canceled", err)
		}
	})
}

// TestGatusPushConcurrent runs eight workers of fifty pushes each through one
// pusher and one client. Run under -race, it fails on any state the pushes
// share. The listener must see every request once, with its own key and query.
func TestGatusPushConcurrent(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.RequestURI]++
		mu.Unlock()
	}))
	defer srv.Close()
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: srv.URL, Client: srv.Client(), Token: okToken})
	if err != nil {
		t.Fatal(err)
	}

	const workers, each = 8, 50
	want := map[string]bool{}
	var wg sync.WaitGroup
	errc := make(chan error, workers*each)
	for w := 0; w < workers; w++ {
		for i := 0; i < each; i++ {
			key := fmt.Sprintf("w%d_k%d", w, i)
			want[fmt.Sprintf("/api/v1/endpoints/%s/external?success=%t&error=e+%s&duration=%s", key, i%2 == 0, key, (time.Duration(i)*time.Millisecond).String())] = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				key := fmt.Sprintf("w%d_k%d", w, i)
				_, err := p.Push(context.Background(), key, courier.GatusResult{
					Success: i%2 == 0, Error: "e " + key, Duration: time.Duration(i) * time.Millisecond, HasDuration: true})
				if err != nil {
					errc <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Error(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != workers*each {
		t.Errorf("listener saw %d distinct requests, want %d", len(seen), workers*each)
	}
	for uri, n := range seen {
		if n != 1 || !want[uri] {
			t.Errorf("request %q seen %d times, expected=%v", uri, n, want[uri])
		}
	}
}

// TestGatusPushGatusFailureAnswers serves each committed Gatus v5.36.0 failure
// answer to Push, which must hand back an *HTTPStatusError with that status
// and body and never a nil error.
func TestGatusPushGatusFailureAnswers(t *testing.T) {
	raw, err := os.ReadFile("testdata/gatus_responses.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Answers []struct {
			Name   string `json:"name"`
			Status int    `json:"status"`
			Body   string `json:"body"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	// The set is pinned here so a shrunken fixture cannot pass.
	if len(f.Answers) != 7 {
		t.Fatalf("fixture holds %d answers, want 7", len(f.Answers))
	}
	statuses := map[int]int{}
	for _, a := range f.Answers {
		statuses[a.Status]++
		t.Run(a.Name, func(t *testing.T) {
			c := newRawCatcher(t, a.Status, a.Body)
			resp, err := newPusher(t, c.srv.URL).Push(context.Background(), "k", courier.GatusResult{Success: true})
			var se *courier.HTTPStatusError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want *HTTPStatusError (response %+v)", err, resp)
			}
			if se.StatusCode != a.Status || string(se.Body) != a.Body {
				t.Errorf("got %d %q, want %d %q", se.StatusCode, se.Body, a.Status, a.Body)
			}
		})
	}
	if statuses[400] != 2 || statuses[401] != 3 || statuses[404] != 1 || statuses[500] != 1 {
		t.Errorf("fixture statuses = %v", statuses)
	}
}

// TestGatusPushFaultsSurface is the Level 2 table: every fault the port's
// client and token function can carry comes back as a non-nil error and a zero
// response, never a silent success.
func TestGatusPushFaultsSurface(t *testing.T) {
	type tc struct {
		name string
		run  func(t *testing.T) (courier.GatusResponse, error)
		want []string
	}
	pushWith := func(client *http.Client, base string, token func() (string, error)) (courier.GatusResponse, error) {
		p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: base, Client: client, Token: token})
		if err != nil {
			return courier.GatusResponse{}, err
		}
		return p.Push(context.Background(), "core_db", courier.GatusResult{Error: "drift"})
	}
	answer := func(status int) func(t *testing.T) (courier.GatusResponse, error) {
		return func(t *testing.T) (courier.GatusResponse, error) {
			c := newRawCatcher(t, status, "body")
			return pushWith(http.DefaultClient, c.srv.URL, okToken)
		}
	}
	cases := []tc{
		{"token error", func(t *testing.T) (courier.GatusResponse, error) {
			return pushWith(http.DefaultClient, "http://127.0.0.1:1", func() (string, error) { return "", errors.New("no secret") })
		}, []string{"resolving gatus token: no secret"}},
		{"empty token", func(t *testing.T) (courier.GatusResponse, error) {
			return pushWith(http.DefaultClient, "http://127.0.0.1:1", func() (string, error) { return "", nil })
		}, []string{"gatus token resolved to an empty value"}},
		{"transport error", func(t *testing.T) (courier.GatusResponse, error) {
			rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("boom") })
			return pushWith(&http.Client{Transport: rt}, "http://gatus.invalid:8080", okToken)
		}, []string{"request to gatus.invalid:8080: ", "/api/v1/endpoints/core_db/external?success=false&error=drift", "boom"}},
		{"refused connection", func(t *testing.T) (courier.GatusResponse, error) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := ln.Addr().String()
			ln.Close()
			return pushWith(http.DefaultClient, "http://"+addr, okToken)
		}, []string{"request to 127.0.0.1:", "error=drift", "core_db"}},
		{"client timeout", func(t *testing.T) (courier.GatusResponse, error) {
			srv := holdingListener(t, nil)
			return pushWith(&http.Client{Timeout: 100 * time.Millisecond}, srv.URL, okToken)
		}, []string{"request to "}},
		{"400", answer(400), []string{"returned status 400: body"}},
		{"401", answer(401), []string{"returned status 401: body"}},
		{"404", answer(404), []string{"returned status 404: body"}},
		{"500", answer(500), []string{"returned status 500: body"}},
		{"body cut short", func(t *testing.T) (courier.GatusResponse, error) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, "short")
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}))
			t.Cleanup(srv.Close)
			return pushWith(http.DefaultClient, srv.URL, okToken)
		}, []string{"reading response from 127.0.0.1:", "unexpected EOF"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, err := c.run(t)
			if err == nil {
				t.Fatalf("fault passed silently: %+v", resp)
			}
			if resp.StatusCode != 0 || resp.Body != nil {
				t.Errorf("non-zero response alongside the error: %+v", resp)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			if strings.Contains(err.Error(), pushToken) {
				t.Errorf("error holds the token: %q", err)
			}
		})
	}
	// A cancelled context is the table's last row, asserted with errors.Is.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := newPusher(t, "http://127.0.0.1:1")
	if _, err := p.Push(ctx, "k", courier.GatusResult{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled push: err = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
