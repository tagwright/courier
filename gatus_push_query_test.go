// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestGatusPushQueryInvariants is the Level 1 test of the query builder. Over
// every combination of success, error text and duration it checks, without
// restating the builder, that the query parses back to its input and that the
// keys come in the order success, error, duration.
func TestGatusPushQueryInvariants(t *testing.T) {
	errs := []string{"", "exit code 1", "  two  spaces ", "a&b=c", "100% done %41 %zz", "1+1", "café ✓", "line\nbreak", "semi;colon ?#/"}
	durs := []struct {
		has bool
		d   time.Duration
	}{
		{false, 0}, {false, 7 * time.Second}, {true, 0}, {true, 250 * time.Millisecond},
		{true, 1500 * time.Millisecond}, {true, time.Minute + time.Millisecond}, {true, 2 * time.Hour}, {true, 40 * time.Microsecond},
	}
	n := 0
	for _, success := range []bool{true, false} {
		for _, e := range errs {
			for _, d := range durs {
				n++
				r := GatusResult{Success: success, Error: e, Duration: d.d, HasDuration: d.has}
				q := gatusPushQuery(r)

				vals, err := url.ParseQuery(q)
				if err != nil {
					t.Fatalf("%+v: query %q does not parse: %v", r, q, err)
				}
				if got := vals.Get("success"); got != map[bool]string{true: "true", false: "false"}[success] {
					t.Errorf("%+v: success = %q", r, got)
				}
				_, hasErr := vals["error"]
				if hasErr != (e != "") || (hasErr && vals.Get("error") != e) {
					t.Errorf("%+v: error did not round-trip in %q", r, q)
				}
				_, hasDur := vals["duration"]
				if hasDur != d.has {
					t.Errorf("%+v: duration presence wrong in %q", r, q)
				}
				if hasDur {
					got, err := time.ParseDuration(vals.Get("duration"))
					if err != nil || got != d.d {
						t.Errorf("%+v: duration %q parses to %v, %v", r, vals.Get("duration"), got, err)
					}
				}

				// Order, and no stray bytes: the names in sequence are a
				// prefix-ordered subsequence of success, error, duration.
				var names []string
				for _, part := range strings.Split(q, "&") {
					names = append(names, part[:strings.IndexByte(part, '=')])
				}
				want := []string{"success"}
				if e != "" {
					want = append(want, "error")
				}
				if d.has {
					want = append(want, "duration")
				}
				if strings.Join(names, ",") != strings.Join(want, ",") {
					t.Errorf("%+v: keys %v in %q, want %v", r, names, q, want)
				}
				if strings.ContainsAny(q, " \n#?") {
					t.Errorf("%+v: query %q holds a raw delimiter", r, q)
				}
			}
		}
	}
	if n != 2*9*8 {
		t.Fatalf("ran %d combinations", n)
	}
}
