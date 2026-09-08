package web

import (
	"bytes"
	"fmt"
	"html/template"

	assets "github.com/gurpreetsingh/afterglow/web"
)

// pageTemplates is parsed once at startup with template.Must. A template that
// does not parse is a broken build, and finding that out on the first request
// instead of at boot is how a container ships broken.
var pageTemplates = template.Must(
	template.New("recap").
		Funcs(template.FuncMap{"stylesheet": styleSheet}).
		ParseFS(assets.FS, "templates/*.html"),
)

// RenderRecap renders the page into a buffer and returns the bytes.
//
// Rendering to a buffer rather than straight to the ResponseWriter is the whole
// point of this function: html/template can fail part-way through, and a
// half-written 200 is exactly the half-rendered page CLAUDE.md forbids. Nothing
// is written to the client until the whole document exists.
func RenderRecap(v RecapView) ([]byte, error) {
	var buf bytes.Buffer
	if err := pageTemplates.ExecuteTemplate(&buf, "recap.html", v); err != nil {
		return nil, fmt.Errorf("web: rendering recap page: %w", err)
	}
	return buf.Bytes(), nil
}
