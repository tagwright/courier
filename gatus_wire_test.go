// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tagwright/courier"
)

// This file holds the settings Gatus sink's wire golden. It pins every byte
// the sink puts on the wire for a fixed set of 77 endpoint keys, so a later
// change to how the sink builds its request cannot slip through unseen.
//
// The golden, testdata/gatus_settings_wire.json, was recorded from the real
// sink at commit 118261a on golang:1.25.14, before any change to it. The
// recorder below is the only thing that writes it, and only when
// built with the record_wire_golden tag (see gatus_wire_record_test.go). The
// checking test never regenerates anything: it compares what the sink sends
// now against the committed file.
//
// Nine rows (the keys listed in gatus_wire_keys_test.go) were later edited by
// hand to the literal target the key rule sends, taken from the recorded Gatus
// vectors. The recorder is not to be run again, since the golden would then
// agree with the sink by construction.
//
// The catcher here records r.RequestURI, the raw request target exactly as it
// came off the wire. It does not use the parsed URL.Path the shared catcher in
// test/integration records, because Path is the decoded form and would hide
// the very bytes this golden exists to pin.

const (
	wireGoldenPath = "testdata/gatus_settings_wire.json"
	wireToken      = "gatus-tok"
	// wireKeyCount and wireKeysDigest pin the key set the golden covers, so it
	// cannot shrink or drift unnoticed. The digest is SHA-256 over each key
	// written as its byte length, a colon, then its bytes, in file order.
	wireKeyCount   = 77
	wireKeysDigest = "6d6259a6b0a70c794b5ad22bfa8c3493b181905af3a7c696482e6a2852d6e21b"
	wireHostToken  = "HOST"
)

// wireRequest is one recorded request.
type wireRequest struct {
	Method             string  `json:"method"`
	RequestURI         string  `json:"request_uri"`
	Authorization      *string `json:"authorization"` // nil when the header is absent
	ContentTypePresent bool    `json:"content_type_present"`
	Body               string  `json:"body"`
}

type wireCase struct {
	Key     string      `json:"key"`
	Failure wireRequest `json:"failure"`
	Success wireRequest `json:"success"`
}

type wireGolden struct {
	Note        string            `json:"note"`
	Commit      string            `json:"commit"`
	GoImage     string            `json:"go_image"`
	Token       string            `json:"token_secret_value"`
	Cases       []wireCase        `json:"cases"`
	ErrorsByHTP map[string]string `json:"error_text_by_status"`
}

// rawCatcher is an httptest server that records each request's method, raw
// request target, Authorization header, Content-Type presence and body.
type rawCatcher struct {
	srv    *httptest.Server
	mu     sync.Mutex
	reqs   []wireRequest
	status int
	reply  string
}

func newRawCatcher(t *testing.T, status int, reply string) *rawCatcher {
	t.Helper()
	c := &rawCatcher{status: status, reply: reply}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec := wireRequest{
			Method:             r.Method,
			RequestURI:         r.RequestURI,
			ContentTypePresent: len(r.Header.Values("Content-Type")) > 0,
			Body:               string(body),
		}
		if vs := r.Header.Values("Authorization"); len(vs) > 0 {
			a := strings.Join(vs, ",")
			rec.Authorization = &a
		}
		c.mu.Lock()
		c.reqs = append(c.reqs, rec)
		c.mu.Unlock()
		w.WriteHeader(c.status)
		_, _ = io.WriteString(w, c.reply)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// only returns the single request the catcher has seen, failing otherwise.
func (c *rawCatcher) only(t *testing.T) wireRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.reqs) != 1 {
		t.Fatalf("catcher saw %d requests, want exactly 1", len(c.reqs))
	}
	return c.reqs[0]
}

// reportThroughSink builds the sink with courier.New and sends h through
// Beacon.Report, the way a tool does.
func reportThroughSink(base, key string, withToken bool, h courier.Health) error {
	settings := map[string]string{"url": base, "endpoint_key": key}
	if withToken {
		settings["token_secret"] = "token"
	}
	b, err := courier.New(courier.Config{
		Telemetry: []courier.TelemetryConfig{{Type: "gatus", Settings: settings}},
	}, func(name string) (string, error) {
		if name == "token" {
			return wireToken, nil
		}
		return "", fmt.Errorf("unknown secret %q", name)
	})
	if err != nil {
		return fmt.Errorf("courier.New: %w", err)
	}
	return b.Report(context.Background(), h)
}

var (
	wireFailure = courier.Health{OK: false, Message: "exit code 1", Duration: 250 * time.Millisecond}
	wireSuccess = courier.Health{OK: true}
)

// captureOne sends h for key through a fresh catcher answering 200 and
// returns the one request it saw.
func captureOne(t *testing.T, key string, withToken bool, h courier.Health) wireRequest {
	t.Helper()
	c := newRawCatcher(t, http.StatusOK, "")
	if err := reportThroughSink(c.srv.URL, key, withToken, h); err != nil {
		t.Fatalf("Report for key %q: %v", key, err)
	}
	return c.only(t)
}

// captureError returns Error() of a failing report against a listener that
// answers status and reply, with the listener's host:port replaced by a fixed
// token so the text is stable from run to run.
func captureError(t *testing.T, status int, reply string) string {
	t.Helper()
	c := newRawCatcher(t, status, reply)
	err := reportThroughSink(c.srv.URL, "k000_web", true, wireFailure)
	if err == nil {
		t.Fatalf("Report against a %d listener returned nil", status)
	}
	u, perr := url.Parse(c.srv.URL)
	if perr != nil {
		t.Fatal(perr)
	}
	return strings.ReplaceAll(err.Error(), u.Host, wireHostToken)
}

func keysDigest(keys []string) string {
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(strconv.Itoa(len(k)) + ":" + k))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func loadWireGolden(t *testing.T) wireGolden {
	t.Helper()
	raw, err := os.ReadFile(wireGoldenPath)
	if err != nil {
		t.Fatalf("reading %s: %v", wireGoldenPath, err)
	}
	var g wireGolden
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		t.Fatalf("decoding %s: %v", wireGoldenPath, err)
	}
	return g
}

// TestGatusSettingsWireGolden replays the golden's 77 keys through the real
// sink and asserts every recorded byte, both for a failing report with a token
// and a passing report without one, plus the error text for a 404 and a 500.
func TestGatusSettingsWireGolden(t *testing.T) {
	g := loadWireGolden(t)

	// The key set is pinned independently of the golden file, so the file
	// cannot be shrunk or have a key edited and still pass.
	keys := make([]string, 0, len(g.Cases))
	for _, c := range g.Cases {
		keys = append(keys, c.Key)
	}
	if len(keys) != wireKeyCount {
		t.Fatalf("golden holds %d keys, want %d", len(keys), wireKeyCount)
	}
	if got := keysDigest(keys); got != wireKeysDigest {
		t.Fatalf("golden key set digest = %s, want %s", got, wireKeysDigest)
	}

	for i, c := range g.Cases {
		wantQueryFail := "duration=250ms&error=exit+code+1&success=false"
		wantQuerySuccess := "duration=0s&success=true"
		// A golden whose recorded query differs from the sink's contract is
		// a bad recording, whatever the sink sends now.
		if !strings.HasSuffix(c.Failure.RequestURI, "/external?"+wantQueryFail) {
			t.Errorf("case %d (%q): recorded failure target %q does not end in the sorted failure query", i, c.Key, c.Failure.RequestURI)
		}
		if !strings.HasSuffix(c.Success.RequestURI, "/external?"+wantQuerySuccess) {
			t.Errorf("case %d (%q): recorded success target %q does not end in the sorted success query", i, c.Key, c.Success.RequestURI)
		}

		gotFail := captureOne(t, c.Key, true, wireFailure)
		if d := diffWireRequest(gotFail, c.Failure); len(d) != 0 {
			t.Errorf("key %q failure report on the wire, differs in %v:\n got  %s\n want %s", c.Key, d, mustJSON(gotFail), mustJSON(c.Failure))
		}
		gotOK := captureOne(t, c.Key, false, wireSuccess)
		if d := diffWireRequest(gotOK, c.Success); len(d) != 0 {
			t.Errorf("key %q success report on the wire, differs in %v:\n got  %s\n want %s", c.Key, d, mustJSON(gotOK), mustJSON(c.Success))
		}
	}

	wantErrs := map[int]string{404: "not found", 500: "boom"}
	for status, reply := range wantErrs {
		got := captureError(t, status, reply)
		want := g.ErrorsByHTP[strconv.Itoa(status)]
		if want == "" {
			t.Fatalf("golden has no error text for status %d", status)
		}
		if got != want {
			t.Errorf("Error() against a %d listener:\n got  %q\n want %q", status, got, want)
		}
	}
	if len(g.ErrorsByHTP) != len(wantErrs) {
		t.Errorf("golden holds %d error texts, want %d", len(g.ErrorsByHTP), len(wantErrs))
	}

	// Shape checks on what was recorded, so a golden cannot pass by being
	// empty of the facts it exists to pin.
	for _, c := range g.Cases {
		for _, r := range []wireRequest{c.Failure, c.Success} {
			if r.Method != http.MethodPost || r.ContentTypePresent || r.Body != "" {
				t.Errorf("key %q: recorded request is not a bare POST: %s", c.Key, mustJSON(r))
			}
		}
		if c.Failure.Authorization == nil || *c.Failure.Authorization != "Bearer "+wireToken {
			t.Errorf("key %q: failure report should carry the bearer token", c.Key)
		}
		if c.Success.Authorization != nil {
			t.Errorf("key %q: success report without a token should carry no Authorization", c.Key)
		}
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return string(b)
}
