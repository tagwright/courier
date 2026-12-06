// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import (
	"encoding/json"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
)

// changedByKeyRule is the set of the 77 golden keys whose segment the key rule
// writes differently from url.PathEscape. The settings sink's golden carries
// each of these rows as a literal request target. It is written out here by
// hand, never computed from the encoder under test.
var changedByKeyRule = []string{
	"k005_db-(primary)",
	"k018_a;b",
	"k020_a!b",
	"k025_a'b",
	"k026_a(b",
	"k027_a)b",
	"k028_a*b",
	"k061_a%41b",
	"k062_a%2fb",
}

// TestGatusSettingsWireChangedRows is the hermetic check on the golden's list
// of changed rows. It fails if the list of nine is not exactly the set of keys
// for which url.PathEscape differs from the key rule, and it checks the
// golden's own text: the 68 other rows still hold the PathEscape segment as
// recorded, and each of the nine holds a different one.
func TestGatusSettingsWireChangedRows(t *testing.T) {
	raw, err := os.ReadFile("testdata/gatus_settings_wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Cases []struct {
			Key     string `json:"key"`
			Failure struct {
				RequestURI string `json:"request_uri"`
			} `json:"failure"`
			Success struct {
				RequestURI string `json:"request_uri"`
			} `json:"success"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Cases) != 77 {
		t.Fatalf("golden holds %d keys, want 77", len(g.Cases))
	}

	listed := map[string]bool{}
	for _, k := range changedByKeyRule {
		listed[k] = true
	}
	if len(listed) != 9 {
		t.Fatalf("the changed list holds %d distinct keys, want 9", len(listed))
	}

	var differs []string
	for _, c := range g.Cases {
		if gatusKeySegment(c.Key) != url.PathEscape(c.Key) {
			differs = append(differs, c.Key)
		}
		// The golden's recorded segment: PathEscape's form for the 68 and
		// something else for the nine.
		for _, uri := range []string{c.Failure.RequestURI, c.Success.RequestURI} {
			seg := strings.TrimPrefix(uri, "/api/v1/endpoints/")
			seg = seg[:strings.Index(seg, "/external?")]
			if listed[c.Key] && seg == url.PathEscape(c.Key) {
				t.Errorf("key %q is listed as changed but its golden row still holds the PathEscape segment %q", c.Key, seg)
			}
			if !listed[c.Key] && seg != url.PathEscape(c.Key) {
				t.Errorf("key %q is not listed as changed but its golden segment %q is not PathEscape's", c.Key, seg)
			}
		}
	}
	sort.Strings(differs)
	want := append([]string(nil), changedByKeyRule...)
	sort.Strings(want)
	if strings.Join(differs, "\n") != strings.Join(want, "\n") {
		t.Errorf("keys where PathEscape differs from the key rule:\n got  %q\n want %q", differs, want)
	}
}
