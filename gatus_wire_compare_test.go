// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tagwright/courier"
)

// diffWireRequest is the comparator the Gatus wire tests share. It compares a
// captured request with the expected one element by element and names every
// element that differs: "method", "path prefix", "key segment", "query order",
// "query success", "query error", "query duration", "authorization",
// "content-type" and "body". The query is compared as the raw text of each
// pair, so a '+' written as "%20" or a hex digit's case is a difference.
func diffWireRequest(got, want wireRequest) []string {
	var d []string
	if got.Method != want.Method {
		d = append(d, "method")
	}
	gp, gs, gq := splitTarget(got.RequestURI)
	wp, ws, wq := splitTarget(want.RequestURI)
	if gp != wp {
		d = append(d, "path prefix")
	}
	if gs != ws {
		d = append(d, "key segment")
	}
	gn, gv := splitQuery(gq)
	wn, wv := splitQuery(wq)
	sameSet := len(gn) == len(wn)
	if sameSet {
		for n := range wv {
			if _, ok := gv[n]; !ok {
				sameSet = false
			}
		}
	}
	if sameSet && strings.Join(gn, ",") != strings.Join(wn, ",") {
		d = append(d, "query order")
	}
	for _, n := range []string{"success", "error", "duration"} {
		g, gok := gv[n]
		w, wok := wv[n]
		if gok != wok || g != w {
			d = append(d, "query "+n)
		}
	}
	if (got.Authorization == nil) != (want.Authorization == nil) ||
		(got.Authorization != nil && *got.Authorization != *want.Authorization) {
		d = append(d, "authorization")
	}
	if len(d) == 0 && got.RequestURI != want.RequestURI {
		// Something outside the named elements differs, such as an extra
		// parameter. It is never allowed to pass.
		d = append(d, "request target")
	}
	if got.ContentTypePresent != want.ContentTypePresent {
		d = append(d, "content-type")
	}
	if got.Body != want.Body {
		d = append(d, "body")
	}
	return d
}

// splitTarget cuts a request target into the route prefix, the key segment and
// the query. A key segment never holds a raw '/', so the segment is what
// follows the last one before "/external?".
func splitTarget(uri string) (prefix, segment, query string) {
	head, query, ok := strings.Cut(uri, "/external?")
	if !ok {
		return uri, "", ""
	}
	i := strings.LastIndexByte(head, '/')
	return head[:i+1], head[i+1:], query
}

func splitQuery(q string) (names []string, vals map[string]string) {
	vals = map[string]string{}
	if q == "" {
		return nil, vals
	}
	for _, part := range strings.Split(q, "&") {
		n, v, _ := strings.Cut(part, "=")
		names = append(names, n)
		vals[n] = v
	}
	return names, vals
}

// knownGood is a captured push through Push, taken from a listener.
func knownGood(t *testing.T) wireRequest {
	t.Helper()
	c := newRawCatcher(t, http.StatusOK, "")
	p, err := courier.NewGatusPusher(courier.GatusPusherConfig{BaseURL: c.srv.URL, Client: http.DefaultClient, Token: okToken})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Push(context.Background(), "k_(a%2fb)", courier.GatusResult{
		Success: false, Error: "exit code 1", Duration: 1500 * time.Millisecond, HasDuration: true})
	if err != nil {
		t.Fatal(err)
	}
	return c.only(t)
}

// TestGatusWireTamperMatrix changes one element of a known-good push at a time
// and asserts the comparator reports exactly that element, so a golden
// comparison cannot pass without actually checking it.
func TestGatusWireTamperMatrix(t *testing.T) {
	good := knownGood(t)
	const wantURI = "/api/v1/endpoints/k_(a%2Fb)/external?success=false&error=exit+code+1&duration=1.5s"
	if good.RequestURI != wantURI {
		t.Fatalf("known-good push is %q, want %q", good.RequestURI, wantURI)
	}
	if d := diffWireRequest(good, good); len(d) != 0 {
		t.Fatalf("the comparator reports %v for identical requests", d)
	}

	str := func(s string) *string { return &s }
	uri := func(old, new string) func(wireRequest) wireRequest {
		return func(r wireRequest) wireRequest {
			if !strings.Contains(r.RequestURI, old) {
				t.Fatalf("matrix row cannot find %q in %q", old, r.RequestURI)
			}
			r.RequestURI = strings.Replace(r.RequestURI, old, new, 1)
			return r
		}
	}
	rows := []struct {
		name   string
		change func(wireRequest) wireRequest
		want   string
	}{
		{"kept key byte encoded", uri("(a", "%28a"), "key segment"},
		{"hex case", uri("%2F", "%2f"), "key segment"},
		{"success flipped", uri("success=false", "success=true"), "query success"},
		{"error dropped", uri("&error=exit+code+1", ""), "query error"},
		{"error added when empty", func(r wireRequest) wireRequest {
			r = uri("&error=exit+code+1", "")(r)
			r.RequestURI = strings.Replace(r.RequestURI, "&duration", "&error=&duration", 1)
			return r
		}, "query error"},
		{"duration dropped", uri("&duration=1.5s", ""), "query duration"},
		{"duration changed", uri("1.5s", "1.6s"), "query duration"},
		{"two parameters swapped", uri("&error=exit+code+1&duration=1.5s", "&duration=1.5s&error=exit+code+1"), "query order"},
		{"space as %20", uri("exit+code+1", "exit%20code%201"), "query error"},
		{"authorization dropped", func(r wireRequest) wireRequest { r.Authorization = nil; return r }, "authorization"},
		{"authorization changed", func(r wireRequest) wireRequest { r.Authorization = str("Bearer other"); return r }, "authorization"},
		{"method changed", func(r wireRequest) wireRequest { r.Method = http.MethodGet; return r }, "method"},
		{"prefix changed", uri("/api/v1/endpoints/", "/api/v2/endpoints/"), "path prefix"},
		{"extra parameter", func(r wireRequest) wireRequest { r.RequestURI += "&x=1"; return r }, "request target"},
		{"body added", func(r wireRequest) wireRequest { r.Body = "x"; return r }, "body"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			d := diffWireRequest(row.change(good), good)
			if len(d) != 1 || d[0] != row.want {
				t.Errorf("comparator reported %v, want exactly [%s]", d, row.want)
			}
		})
	}
}
