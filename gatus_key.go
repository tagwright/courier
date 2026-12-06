// SPDX-License-Identifier: GPL-3.0-or-later
// Copyright (C) 2026 techgaud

package courier

import "strings"

const upperHex = "0123456789ABCDEF"

// gatusKeySegment builds the one path segment that names a Gatus external
// endpoint in a push URL. Gatus matches the raw segment against the endpoint's
// key and never unescapes it, so the bytes written must be the ones the
// endpoint's key holds once Gatus's own router has seen them.
//
// The rule:
//   - If every '%' in key starts a %XX with two hex digits, a valid encoding is
//     kept. An encoded unreserved byte (letter, digit, '-', '.', '_', '~') is
//     written decoded, and any other valid encoding is written with upper-case
//     hex.
//   - A letter, a digit and each of - . _ ~ ! $ & ' ( ) * + , ; = : @ is
//     written as it is.
//   - Any other byte is written as '%' and two upper-case hex digits. That
//     includes '?', '#' and '/', because a key is one segment, and a '%' when
//     any percent sign in key is not a valid encoding.
//
// This is the form the Python requests library sends for a path, which is what
// the recorded Gatus vectors were taken with, except that requests leaves '?'
// and '#' raw and so splits the URL.
func gatusKeySegment(key string) string {
	validPercent := true
	for i := 0; i < len(key); i++ {
		if key[i] == '%' && !(i+2 < len(key) && isHexDigit(key[i+1]) && isHexDigit(key[i+2])) {
			validPercent = false
			break
		}
	}

	var b strings.Builder
	b.Grow(len(key) + 8)
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case c == '%' && validPercent:
			v := hexValue(key[i+1])<<4 | hexValue(key[i+2])
			if isUnreserved(v) {
				b.WriteByte(v)
			} else {
				writePercent(&b, v)
			}
			i += 2
		case isUnreserved(c) || strings.IndexByte("!$&'()*+,;=:@", c) >= 0:
			b.WriteByte(c)
		default:
			writePercent(&b, c)
		}
	}
	return b.String()
}

func writePercent(b *strings.Builder, c byte) {
	b.WriteByte('%')
	b.WriteByte(upperHex[c>>4])
	b.WriteByte(upperHex[c&0x0f])
}

func isUnreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexValue(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}
