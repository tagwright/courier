// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

//go:build record_wire_golden

package courier_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// wireVectorsDigest is the SHA-256 of the vectors file the keys come from.
const wireVectorsDigest = "f8bb3ba5047f15d7fcb305cf0ebb94dac53810b0190b662ff3fc5490367adfc5"

// TestRecordGatusSettingsWireGolden writes the golden from the real sink. It
// is built only with -tags record_wire_golden and needs COURIER_RECORD_WIRE_GOLDEN
// to name the key vectors file. It must be run on the tree at 118261a, before the sink changes. Run later,
// it would record the changed sink's own output and the golden would then
// agree with the code by construction, so do not.
func TestRecordGatusSettingsWireGolden(t *testing.T) {
	src := os.Getenv("COURIER_RECORD_WIRE_GOLDEN")
	if src == "" {
		t.Fatal("set COURIER_RECORD_WIRE_GOLDEN to the key vectors file to record the golden")
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != wireVectorsDigest {
		t.Fatalf("vectors file digest = %s, want %s", got, wireVectorsDigest)
	}
	var vf struct {
		Vectors []struct {
			Key string `json:"gatus_key"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(vf.Vectors))
	for _, v := range vf.Vectors {
		keys = append(keys, v.Key)
	}
	if len(keys) != wireKeyCount || keysDigest(keys) != wireKeysDigest {
		t.Fatalf("key set from the vectors file does not match the pinned count and digest")
	}

	g := wireGolden{
		Note: "The settings Gatus sink's wire, recorded from the real sink before any change to it. " +
			"request_uri is the raw request target as received, not a parsed path. " +
			"error_text_by_status holds Error() of a failing report with the listener's host:port replaced by HOST.",
		Commit:      "118261a",
		GoImage:     "golang:1.25.14",
		Token:       wireToken,
		ErrorsByHTP: map[string]string{},
	}
	for _, k := range keys {
		g.Cases = append(g.Cases, wireCase{
			Key:     k,
			Failure: captureOne(t, k, true, wireFailure),
			Success: captureOne(t, k, false, wireSuccess),
		})
	}
	g.ErrorsByHTP["404"] = captureError(t, 404, "not found")
	g.ErrorsByHTP["500"] = captureError(t, 500, "boom")

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wireGoldenPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%d bytes)", wireGoldenPath, buf.Len())
}
