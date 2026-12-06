// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The key rule is tested by invariant over the input space, then against the
// 77 recorded vectors. The invariants do not reimplement the rule: each states
// one property of the output.

const (
	keyVectorsPath   = "testdata/gatus_keys_v5.36.0.json"
	keyVectorsDigest = "f8bb3ba5047f15d7fcb305cf0ebb94dac53810b0190b662ff3fc5490367adfc5"
	keyPathPrefix    = "/api/v1/endpoints/"
	keyPathSuffix    = "/external?success=true"
)

// keptMarks are the punctuation bytes the rule writes as they are.
const keptMarks = "-._~!$&'()*+,;=:@"

func isKept(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
		strings.IndexByte(keptMarks, b) >= 0
}

var segmentShape = regexp.MustCompile(`^([A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-F]{2})*$`)

// tokens splits an encoded segment into single bytes and %XX triplets.
func tokens(t *testing.T, seg string) []string {
	t.Helper()
	var out []string
	for i := 0; i < len(seg); {
		if seg[i] == '%' {
			if i+3 > len(seg) {
				t.Fatalf("segment %q ends inside a %%XX", seg)
			}
			out = append(out, seg[i:i+3])
			i += 3
			continue
		}
		out = append(out, seg[i:i+1])
		i++
	}
	return out
}

func hasInvalidPercent(key string) bool {
	isHex := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
	}
	for i := 0; i < len(key); i++ {
		if key[i] != '%' {
			continue
		}
		if i+2 >= len(key) || !isHex(key[i+1]) || !isHex(key[i+2]) {
			return true
		}
	}
	return false
}

// checkInvariants asserts the properties every key's segment must have.
func checkInvariants(t *testing.T, key string) {
	t.Helper()
	seg := gatusKeySegment(key)
	if !segmentShape.MatchString(seg) {
		t.Fatalf("key %q: segment %q holds a byte outside letters, digits, the kept marks and upper-case %%XX", key, seg)
	}
	toks := tokens(t, seg)

	if !strings.Contains(key, "%") {
		// A key with no percent sign unescapes back to itself.
		back, err := url.PathUnescape(seg)
		if err != nil || back != key {
			t.Fatalf("key %q: segment %q unescapes to %q (err %v)", key, seg, back, err)
		}
		// A kept byte comes out unchanged and in order, and nothing else is
		// written as a single byte.
		var keptIn, singlesOut []byte
		for i := 0; i < len(key); i++ {
			if isKept(key[i]) {
				keptIn = append(keptIn, key[i])
			}
		}
		for _, tk := range toks {
			if len(tk) == 1 {
				singlesOut = append(singlesOut, tk[0])
			}
		}
		if string(keptIn) != string(singlesOut) {
			t.Fatalf("key %q: kept bytes %q, single bytes in segment %q (%q)", key, keptIn, singlesOut, seg)
		}
		// Every non-kept byte becomes exactly one %XX, so the token count is
		// the key's byte count.
		if len(toks) != len(key) {
			t.Fatalf("key %q: %d tokens for %d bytes (%q)", key, len(toks), len(key), seg)
		}
	}

	if hasInvalidPercent(key) {
		// One invalid percent sign makes every percent sign literal.
		n := 0
		for _, tk := range toks {
			if tk == "%25" {
				n++
			}
		}
		if want := strings.Count(key, "%"); n != want {
			t.Fatalf("key %q has an invalid %%: %d of %d percent signs written %%25 (%q)", key, n, want, seg)
		}
	}
}

// classSample holds one byte or rune from each class the rule distinguishes.
var classSample = []string{
	"a", "Z", "7", // letter, digit
	"-", ".", "_", "~", // unreserved marks
	"!", "$", "&", "'", "(", ")", "*", "+", ",", ";", "=", // kept sub-delims
	":", "@",
	"%", "?", "#", "/", " ", "\x00", "\x1f", "\x7f", "\\", "\"", "<", "[",
	"é", "日", "😀",
}

func TestGatusKeySegmentEveryByte(t *testing.T) {
	for b := 0; b <= 0x7f; b++ {
		checkInvariants(t, string([]byte{byte(b)}))
	}
	// Every byte 0x80 to 0xFF alone (invalid UTF-8), and every valid two-byte
	// rune, which covers 0x80-0xBF and 0xC2-0xDF in context.
	for b := 0x80; b <= 0xff; b++ {
		checkInvariants(t, string([]byte{byte(b)}))
	}
	for lead := 0xc2; lead <= 0xdf; lead++ {
		for cont := 0x80; cont <= 0xbf; cont++ {
			r := string([]byte{byte(lead), byte(cont)})
			checkInvariants(t, r)
			checkInvariants(t, "k"+r+"z")
		}
	}
}

func TestGatusKeySegmentPairs(t *testing.T) {
	for _, a := range classSample {
		for _, b := range classSample {
			checkInvariants(t, a+b)
			checkInvariants(t, "k_"+a+b)
		}
	}
}

func TestGatusKeySegmentPercentRules(t *testing.T) {
	cases := []struct{ key, want string }{
		// An encoded unreserved byte comes out decoded.
		{"a%41b", "aAb"},
		{"a%7eb", "a~b"},
		{"a%2db", "a-b"},
		{"a%2Eb", "a.b"},
		{"a%5Fb", "a_b"},
		{"a%30b", "a0b"},
		// Any other valid encoding stays encoded, hex upper-cased.
		{"a%2fb", "a%2Fb"},
		{"a%3bb", "a%3Bb"},
		{"a%21b", "a%21b"},
		{"a%c3%a9", "a%C3%A9"},
		// One invalid percent sign makes every percent sign literal, the
		// valid-looking ones included.
		{"100%", "100%25"},
		{"a%b", "a%25b"},
		{"%41%zz", "%2541%25zz"},
		{"%zz%41", "%25zz%2541"},
		{"%41%", "%2541%25"},
		{"%4", "%254"},
		{"%", "%25"},
	}
	for _, c := range cases {
		if got := gatusKeySegment(c.key); got != c.want {
			t.Errorf("gatusKeySegment(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

type keyVector struct {
	Key           string `json:"gatus_key"`
	RequestTarget string `json:"request_target"`
	Status        int    `json:"status"`
}

func loadKeyVectors(t *testing.T) []keyVector {
	t.Helper()
	raw, err := os.ReadFile(keyVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != keyVectorsDigest {
		t.Fatalf("%s digest = %s, want %s (the file is copied, never edited)", keyVectorsPath, got, keyVectorsDigest)
	}
	var f struct {
		Vectors []keyVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Vectors) != 77 {
		t.Fatalf("%d vectors, want 77", len(f.Vectors))
	}
	return f.Vectors
}

// TestGatusKeySegmentVectors checks the rule against the segment autogatus's
// Python pusher sent for each of the 77 keys. k017 is the one exception:
// requests left the "?" raw, which split the URL, and the rule encodes it.
func TestGatusKeySegmentVectors(t *testing.T) {
	const k017Key, k017Segment = "k017_a?b", "k017_a%3Fb"
	seen017 := false
	for _, v := range loadKeyVectors(t) {
		if !strings.HasPrefix(v.RequestTarget, keyPathPrefix) {
			t.Fatalf("vector %q: unexpected target %q", v.Key, v.RequestTarget)
		}
		rest := strings.TrimPrefix(v.RequestTarget, keyPathPrefix)
		var want string
		if v.Key == k017Key {
			seen017 = true
			if rest != "k017_a?b/external&success=true" {
				t.Fatalf("k017 vector changed: %q", rest)
			}
			want = k017Segment
		} else {
			if !strings.HasSuffix(rest, keyPathSuffix[len("/"):]) || !strings.HasSuffix(v.RequestTarget, keyPathSuffix) {
				t.Fatalf("vector %q: unexpected target %q", v.Key, v.RequestTarget)
			}
			want = strings.TrimSuffix(v.RequestTarget[len(keyPathPrefix):], keyPathSuffix)
		}
		if got := gatusKeySegment(v.Key); got != want {
			t.Errorf("gatusKeySegment(%q) = %q, want %q", v.Key, got, want)
		}
		checkInvariants(t, v.Key)
	}
	if !seen017 {
		t.Fatal("no k017 vector")
	}
}
