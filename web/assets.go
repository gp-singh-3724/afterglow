// Package assets carries the recap page's template and stylesheet into the
// binary.
//
// It exists only because go:embed cannot reach outside its own directory and
// CLAUDE.md's repo layout puts the templates at web/templates. Embedding them
// is what makes the container self-contained: no file paths to get wrong at
// deploy time, and no chance of a page rendering against a stale checkout.
package assets

import "embed"

//go:embed templates/*.html static/*.css
var FS embed.FS
