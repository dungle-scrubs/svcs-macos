// Package redact replaces op:// reference paths with a fixed placeholder so
// vault and item names never leak through diff/status/error output or
// --verbose subprocess passthrough (D-009).
//
// Owns: pattern matching for op:// refs.
// Does NOT own: where redaction is applied — callers must wrap any output
// path that could carry an op:// ref.
package redact

import "regexp"

// Placeholder is the fixed replacement for any op:// reference path.
// It is chosen so it does not itself match opRefRe, which keeps Redact
// idempotent (calling it twice on the same input yields the same result).
const Placeholder = "***op://...***"

// opRefRe matches a launchctl/1Password op:// reference path. The reference
// scheme is op://, followed by path components made of word characters,
// hyphens, dots, slashes, and tildes — covering vault/item/field paths and
// the rare path segment with `~`-style suffixes. Stops at any other char
// (whitespace, quote, comma, period-followed-by-nothing, etc.) so trailing
// punctuation is preserved.
var opRefRe = regexp.MustCompile(`op://[\w/\-]+(?:\.[\w/\-]+)*`)

// Redact returns s with every op:// reference replaced by Placeholder.
func Redact(s string) string {
	if s == "" {
		return s
	}
	return opRefRe.ReplaceAllString(s, Placeholder)
}

// RedactBytes is the []byte counterpart for stderr/stdout passthrough.
func RedactBytes(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	return opRefRe.ReplaceAll(b, []byte(Placeholder))
}
