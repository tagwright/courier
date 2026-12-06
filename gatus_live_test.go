// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tagwright/courier"
)

// These tests carry a one-off live capture forward. testdata/gatus_live_v5.36.0.json
// holds what Gatus v5.36.0, at the pinned digest, answered to courier: the
// request each push sent, Gatus's status and body, and what Gatus stored, read
// back through its own API. testdata/PROVENANCE.txt says how it was recorded.
// The tests check the capture holds the facts it was taken to prove, and that
// courier still sends byte for byte the requests Gatus answered then.

const (
	liveCapturePath = "testdata/gatus_live_v5.36.0.json"
	liveGatusImage  = "ghcr.io/twin/gatus@sha256:c5f210d095fa78e6efaa20ffeb14803f2ba4f10615e16a6d12087697149617f0"
	liveBefore      = "118261ab0042518b8814872597f313ec222fd7ec"
	liveAfter       = "60d7822fe047f01ed8c6fd69866eb27f7d6d5c9d"
	liveBaseKey     = "base_base"
)

// liveRegainedKeys are the 8 keys url.PathEscape lost and the key rule reaches.
var liveRegainedKeys = []string{
	"k005_db-(primary)", "k018_a;b", "k020_a!b", "k025_a'b",
	"k026_a(b", "k027_a)b", "k028_a*b", "k062_a%2fb",
}

type liveExchange struct {
	Key     string      `json:"key"`
	Request wireRequest `json:"request"`
	Status  int         `json:"status"`
	Body    string      `json:"body"`
}

type liveResult struct {
	Success     bool   `json:"success"`
	Error       string `json:"error"`
	DurationNS  int64  `json:"duration_ns"`
	HasDuration bool   `json:"has_duration"`
}

func (r liveResult) gatus() courier.GatusResult {
	return courier.GatusResult{Success: r.Success, Error: r.Error, Duration: time.Duration(r.DurationNS), HasDuration: r.HasDuration}
}

type liveSink struct {
	Commit string `json:"commit"`
	Health struct {
		OK         bool  `json:"ok"`
		DurationNS int64 `json:"duration_ns"`
	} `json:"health"`
	Exchanges []liveExchange `json:"exchanges"`
}

type liveScenario struct {
	Name     string          `json:"name"`
	Key      string          `json:"key"`
	Token    string          `json:"token"`
	Result   *liveResult     `json:"result"`
	Exchange liveExchange    `json:"exchange"`
	Statuses json.RawMessage `json:"statuses"`
}

type liveCapture struct {
	Note          string   `json:"note"`
	GatusImage    string   `json:"gatus_image"`
	GatusImageID  string   `json:"gatus_image_id"`
	EngineImage   string   `json:"engine_image"`
	GoImage       string   `json:"go_image"`
	CapturedAt    string   `json:"captured_at"`
	VectorsSHA256 string   `json:"vectors_sha256"`
	Token         string   `json:"token"`
	StatusesList  []string `json:"statuses_list"`
	SinkBefore    liveSink `json:"sink_before"`
	SinkAfter     liveSink `json:"sink_after"`
	Push          struct {
		Commit    string         `json:"commit"`
		Result    liveResult     `json:"result"`
		Exchanges []liveExchange `json:"exchanges"`
	} `json:"push"`
	ReadBack []liveScenario `json:"readback"`
}

type liveVector struct {
	Key    string `json:"gatus_key"`
	Status int    `json:"status"`
}

func loadLiveCapture(t *testing.T) liveCapture {
	t.Helper()
	raw, err := os.ReadFile(liveCapturePath)
	if err != nil {
		t.Fatalf("reading %s: %v", liveCapturePath, err)
	}
	var c liveCapture
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("decoding %s: %v", liveCapturePath, err)
	}
	return c
}

func loadLiveVectors(t *testing.T) []liveVector {
	t.Helper()
	raw, err := os.ReadFile("testdata/gatus_keys_v5.36.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Vectors []liveVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Vectors) != 77 {
		t.Fatalf("%d vectors, want 77", len(f.Vectors))
	}
	return f.Vectors
}

// checkLiveKeys asserts a captured run holds one exchange per vector, in the
// vectors' order.
func checkLiveKeys(t *testing.T, run string, vecs []liveVector, ex []liveExchange) {
	t.Helper()
	if len(ex) != len(vecs) {
		t.Fatalf("%s: %d exchanges, want %d", run, len(ex), len(vecs))
	}
	for i, v := range vecs {
		if ex[i].Key != v.Key {
			t.Fatalf("%s: exchange %d is for key %q, want %q", run, i, ex[i].Key, v.Key)
		}
	}
}

// checkLiveCounts asserts how many of a run's answers were 200 and 404, and
// that no other status came back.
func checkLiveCounts(t *testing.T, run string, ex []liveExchange, want200, want404 int) {
	t.Helper()
	n := map[int]int{}
	for _, e := range ex {
		n[e.Status]++
	}
	if n[http.StatusOK] != want200 || n[http.StatusNotFound] != want404 || len(n) > 2 {
		t.Errorf("%s: statuses %v, want %d of 200 and %d of 404", run, n, want200, want404)
	}
}

// checkLiveBody asserts the body Gatus gave with a status: empty on a 200 and
// "not found" on a 404.
func checkLiveBody(t *testing.T, run string, e liveExchange) {
	t.Helper()
	want := map[int]string{http.StatusOK: "", http.StatusNotFound: "not found"}[e.Status]
	if e.Body != want {
		t.Errorf("%s: key %q answered %d with body %q, want %q", run, e.Key, e.Status, e.Body, want)
	}
}

func livePush(t *testing.T, base, token, key string, r courier.GatusResult) (courier.GatusResponse, error) {
	t.Helper()
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{
		BaseURL: base,
		Client:  http.DefaultClient,
		Token:   func() (string, error) { return token, nil },
	})
	if err != nil {
		t.Fatalf("NewGatusPusher: %v", err)
	}
	return p.Push(context.Background(), key, r)
}

func liveReport(base, key, token string, h courier.Health) error {
	b, err := courier.New(courier.Config{
		Telemetry: []courier.TelemetryConfig{{Type: "gatus", Settings: map[string]string{
			"url": base, "endpoint_key": key, "token_secret": "token",
		}}},
	}, func(name string) (string, error) {
		if name == "token" {
			return token, nil
		}
		return "", fmt.Errorf("unknown secret %q", name)
	})
	if err != nil {
		return fmt.Errorf("courier.New: %w", err)
	}
	return b.Report(context.Background(), h)
}

// replayPush sends the captured push again through Push to a listener that
// gives Gatus's captured answer. The request must match the captured one in
// every element the wire comparator checks, and Push must report the answer the
// way the push API promises: a nil error with the status on a 2xx, and an
// *HTTPStatusError holding the status and the raw body otherwise.
func replayPush(t *testing.T, run, token, key string, r courier.GatusResult, e liveExchange) {
	t.Helper()
	c := newRawCatcher(t, e.Status, e.Body)
	resp, err := livePush(t, c.srv.URL, token, key, r)
	if d := diffWireRequest(c.only(t), e.Request); len(d) > 0 {
		t.Errorf("%s: key %q: Push's request differs from the captured one in %v", run, key, d)
	}
	if e.Status >= 200 && e.Status < 300 {
		if err != nil || resp.StatusCode != e.Status {
			t.Errorf("%s: key %q: Push = (%d, %v) on a captured %d", run, key, resp.StatusCode, err, e.Status)
		}
		return
	}
	var hse *courier.HTTPStatusError
	if !errors.As(err, &hse) || hse.StatusCode != e.Status || string(hse.Body) != e.Body {
		t.Errorf("%s: key %q: Push error = %v on a captured %d %q", run, key, err, e.Status, e.Body)
	}
}

// TestGatusLiveCaptureProvenance checks the capture names the pinned Gatus and
// the vectors it was configured from, and that Gatus listed exactly the 77
// vector keys and the plain base endpoint before the pushes.
func TestGatusLiveCaptureProvenance(t *testing.T) {
	c := loadLiveCapture(t)
	if c.GatusImage != liveGatusImage {
		t.Errorf("gatus_image = %q, want %q", c.GatusImage, liveGatusImage)
	}
	raw, err := os.ReadFile("testdata/gatus_keys_v5.36.0.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); c.VectorsSHA256 != got {
		t.Errorf("vectors_sha256 = %s, the vectors file hashes to %s", c.VectorsSHA256, got)
	}
	want := []string{liveBaseKey}
	for _, v := range loadLiveVectors(t) {
		want = append(want, v.Key)
	}
	sort.Strings(want)
	if !reflect.DeepEqual(c.StatusesList, want) {
		t.Errorf("statuses_list holds %d keys, want exactly the 77 vector keys and %q", len(c.StatusesList), liveBaseKey)
	}
	for run, commit := range map[string]string{
		"sink_before": c.SinkBefore.Commit, "sink_after": c.SinkAfter.Commit, "push": c.Push.Commit,
	} {
		want := liveAfter
		if run == "sink_before" {
			want = liveBefore
		}
		if commit != want {
			t.Errorf("%s.commit = %q, want %q", run, commit, want)
		}
	}
}

// TestGatusLivePushMatchesCapture checks the 77 keys through Push. Gatus
// answered each key, pushed with success=true, with the vector's recorded
// status (51 of 200 and 26 of 404), and Push today sends the request target
// Gatus answered then.
func TestGatusLivePushMatchesCapture(t *testing.T) {
	c := loadLiveCapture(t)
	vecs := loadLiveVectors(t)
	checkLiveKeys(t, "push", vecs, c.Push.Exchanges)
	if c.Push.Result != (liveResult{Success: true}) {
		t.Fatalf("push.result = %+v, want success=true and nothing else", c.Push.Result)
	}
	for i, v := range vecs {
		e := c.Push.Exchanges[i]
		if e.Status != v.Status {
			t.Errorf("push: key %q answered %d live, the vector records %d", v.Key, e.Status, v.Status)
		}
		checkLiveBody(t, "push", e)
		replayPush(t, "push", c.Token, v.Key, c.Push.Result.gatus(), e)
	}
	checkLiveCounts(t, "push", c.Push.Exchanges, 51, 26)
}

// TestGatusLiveSinkMatchesCapture checks the 77 keys through the settings
// sink, by courier.New and Beacon.Report. The sink at 118261a, on
// url.PathEscape, got 404 for the 26 keys the vectors record as 404 plus the 8
// keys url.PathEscape lost, 34 in all, and 200 for the other 43. After the key
// rule every key gets the vector's status, 51 of 200 and 26 of 404, and the
// sink today sends the request target Gatus answered then.
func TestGatusLiveSinkMatchesCapture(t *testing.T) {
	c := loadLiveCapture(t)
	vecs := loadLiveVectors(t)
	checkLiveKeys(t, "sink_before", vecs, c.SinkBefore.Exchanges)
	checkLiveKeys(t, "sink_after", vecs, c.SinkAfter.Exchanges)
	if c.SinkBefore.Health != c.SinkAfter.Health || !c.SinkAfter.Health.OK {
		t.Fatalf("sink health before %+v, after %+v, want the same passing report", c.SinkBefore.Health, c.SinkAfter.Health)
	}
	h := courier.Health{OK: c.SinkAfter.Health.OK, Duration: time.Duration(c.SinkAfter.Health.DurationNS)}

	regained := map[string]bool{}
	for _, k := range liveRegainedKeys {
		regained[k] = true
	}
	changed := map[string]bool{"k061_a%41b": true}
	for _, k := range liveRegainedKeys {
		changed[k] = true
	}
	for i, v := range vecs {
		before, after := c.SinkBefore.Exchanges[i], c.SinkAfter.Exchanges[i]

		wantBefore := v.Status
		if regained[v.Key] {
			wantBefore = http.StatusNotFound
		}
		if before.Status != wantBefore {
			t.Errorf("sink_before: key %q answered %d live, want %d", v.Key, before.Status, wantBefore)
		}
		if after.Status != v.Status {
			t.Errorf("sink_after: key %q answered %d live, the vector records %d", v.Key, after.Status, v.Status)
		}
		checkLiveBody(t, "sink_before", before)
		checkLiveBody(t, "sink_after", after)

		// The 118261a sink wrote the key with url.PathEscape, and the request
		// changed in the key segment alone, for exactly the 9 keys whose segment the
		// key rule changed.
		_, _, query := splitTarget(after.Request.RequestURI)
		wantOld := "/api/v1/endpoints/" + url.PathEscape(v.Key) + "/external?" + query
		if before.Request.RequestURI != wantOld {
			t.Errorf("sink_before: key %q sent %q, want url.PathEscape's %q", v.Key, before.Request.RequestURI, wantOld)
		}
		d := diffWireRequest(before.Request, after.Request)
		switch {
		case changed[v.Key] && !reflect.DeepEqual(d, []string{"key segment"}):
			t.Errorf("key %q: before and after differ in %v, want the key segment alone", v.Key, d)
		case !changed[v.Key] && len(d) > 0:
			t.Errorf("key %q: before and after differ in %v, want no change", v.Key, d)
		}

		cc := newRawCatcher(t, after.Status, after.Body)
		err := liveReport(cc.srv.URL, v.Key, c.Token, h)
		if d := diffWireRequest(cc.only(t), after.Request); len(d) > 0 {
			t.Errorf("sink_after: key %q: the sink's request differs from the captured one in %v", v.Key, d)
		}
		switch {
		case after.Status == http.StatusOK && err != nil:
			t.Errorf("sink_after: key %q: Report = %v on a captured 200", v.Key, err)
		case after.Status != http.StatusOK && (err == nil || !strings.Contains(err.Error(), fmt.Sprintf("returned status %d", after.Status))):
			t.Errorf("sink_after: key %q: Report = %v on a captured %d", v.Key, err, after.Status)
		}
	}
	checkLiveCounts(t, "sink_before", c.SinkBefore.Exchanges, 43, 34)
	checkLiveCounts(t, "sink_after", c.SinkAfter.Exchanges, 51, 26)
}

type liveStored struct {
	Key     string                       `json:"key"`
	Results []map[string]json.RawMessage `json:"results"`
}

// liveOneResult decodes a scenario's read-back and returns its one stored result.
func liveOneResult(t *testing.T, s liveScenario) map[string]json.RawMessage {
	t.Helper()
	var st liveStored
	if err := json.Unmarshal(s.Statuses, &st); err != nil {
		t.Fatalf("%s: read-back: %v", s.Name, err)
	}
	if st.Key != s.Key {
		t.Errorf("%s: read-back key %q, want %q", s.Name, st.Key, s.Key)
	}
	if len(st.Results) != 1 {
		t.Fatalf("%s: %d stored results, want 1", s.Name, len(st.Results))
	}
	return st.Results[0]
}

func liveField(t *testing.T, name string, res map[string]json.RawMessage, field string, want any) {
	t.Helper()
	raw, ok := res[field]
	var got bytes.Buffer
	if ok && json.Compact(&got, raw) != nil {
		t.Fatalf("%s: stored %s is not JSON: %s", name, field, raw)
	}
	if want == nil {
		if ok {
			t.Errorf("%s: stored %s = %s, want the field absent", name, field, got.Bytes())
		}
		return
	}
	wantJSON, _ := json.Marshal(want)
	if !ok || !bytes.Equal(got.Bytes(), wantJSON) {
		t.Errorf("%s: stored %s = %s (present %v), want %s", name, field, got.Bytes(), ok, wantJSON)
	}
}

// TestGatusLiveReadBack checks what Gatus stored, read back through its API,
// for a failure with a duration, for a success that carried an error, and for
// the duration form autogatus's Python pusher writes, and the 401 and 404
// bodies.
func TestGatusLiveReadBack(t *testing.T) {
	c := loadLiveCapture(t)
	byName := map[string]liveScenario{}
	for _, s := range c.ReadBack {
		if _, dup := byName[s.Name]; dup {
			t.Fatalf("scenario %q captured twice", s.Name)
		}
		byName[s.Name] = s
	}
	names := []string{
		"failure_with_error_and_duration", "success_with_error_no_duration",
		"b5_duration_form", "wrong_token", "unconfigured_key",
	}
	if len(byName) != len(names) {
		t.Fatalf("%d scenarios, want %d", len(byName), len(names))
	}
	for _, n := range names {
		s, ok := byName[n]
		if !ok {
			t.Fatalf("scenario %q missing", n)
		}
		if n != "b5_duration_form" {
			if s.Result == nil {
				t.Fatalf("%s: no result recorded", n)
			}
			replayPush(t, n, s.Token, s.Key, s.Result.gatus(), s.Exchange)
		}
	}

	fail := byName["failure_with_error_and_duration"]
	if *fail.Result != (liveResult{Success: false, Error: "boom", DurationNS: int64(1500 * time.Millisecond), HasDuration: true}) {
		t.Errorf("failure result = %+v", *fail.Result)
	}
	res := liveOneResult(t, fail)
	liveField(t, fail.Name, res, "success", false)
	liveField(t, fail.Name, res, "errors", []string{"boom"})
	liveField(t, fail.Name, res, "duration", 1500000000)

	okErr := byName["success_with_error_no_duration"]
	if *okErr.Result != (liveResult{Success: true, Error: "ignored"}) {
		t.Errorf("success result = %+v", *okErr.Result)
	}
	res = liveOneResult(t, okErr)
	liveField(t, okErr.Name, res, "success", true)
	liveField(t, okErr.Name, res, "errors", nil)
	liveField(t, okErr.Name, res, "duration", 0)

	// The Python pusher wrote 1500ms, courier writes 1.5s, and Gatus stored the same value.
	pyForm := byName["b5_duration_form"]
	const pyTarget = "/api/v1/endpoints/rb_b5/external?success=true&duration=1500ms"
	if pyForm.Exchange.Request.RequestURI != pyTarget || pyForm.Exchange.Status != http.StatusOK {
		t.Errorf("Python pusher form sent %q and got %d, want %q and 200", pyForm.Exchange.Request.RequestURI, pyForm.Exchange.Status, pyTarget)
	}
	if !strings.HasSuffix(fail.Exchange.Request.RequestURI, "&duration=1.5s") {
		t.Errorf("courier's failure push sent %q, want duration=1.5s", fail.Exchange.Request.RequestURI)
	}
	res = liveOneResult(t, pyForm)
	liveField(t, pyForm.Name, res, "success", true)
	liveField(t, pyForm.Name, res, "duration", 1500000000)

	for name, want := range map[string]struct {
		status int
		body   string
	}{
		"wrong_token":      {http.StatusUnauthorized, "invalid token"},
		"unconfigured_key": {http.StatusNotFound, "not found"},
	} {
		s := byName[name]
		if s.Exchange.Status != want.status || s.Exchange.Body != want.body {
			t.Errorf("%s: captured %d %q, want %d %q", name, s.Exchange.Status, s.Exchange.Body, want.status, want.body)
		}
		if len(s.Statuses) != 0 {
			t.Errorf("%s: a read-back was captured for a refused push", name)
		}
	}
}
