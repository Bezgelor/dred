package web

import (
	"bytes"
	"html/template"
	"net/url"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

var overviewMarkdown = goldmark.New(goldmark.WithRendererOptions(
	html.WithHardWraps(),
	renderer.WithNodeRenderers(util.Prioritized(overviewRenderer{}, 100)),
))

// Goldmark's safe defaults omit raw HTML blocks. Preserve inline tags as
// literal text, show image captions only, and link only to web pages.
type overviewRenderer struct{}

func (overviewRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	for _, kind := range []ast.NodeKind{ast.KindImage, ast.KindRawHTML, ast.KindLink, ast.KindAutoLink, ast.KindHeading} {
		r.Register(kind, renderOverviewNode)
	}
}

func renderOverviewNode(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	switch n := node.(type) {
	case *ast.Heading:
		// The project and Overview already occupy the first two heading levels.
		if entering {
			w.WriteString("<h")
		} else {
			w.WriteString("</h")
		}
		w.WriteByte('0' + byte(min(n.Level+2, 6)))
		w.WriteString(">")
	case *ast.RawHTML:
		if entering {
			w.Write(util.EscapeHTML(n.Segments.Value(src)))
		}
	case *ast.Link:
		overviewLink(w, n.Destination, entering)
	case *ast.AutoLink:
		if entering {
			overviewLink(w, n.URL(src), true)
			w.Write(util.EscapeHTML(n.Label(src)))
			overviewLink(w, n.URL(src), false)
		}
	case *ast.Image:
		// Render children (alt text) without requesting the image.
	}
	return ast.WalkContinue, nil
}

func overviewLink(w util.BufWriter, dest []byte, entering bool) {
	u, err := url.Parse(string(dest))
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return
	}
	if entering {
		w.WriteString(`<a href="`)
		w.Write(util.EscapeHTML(dest))
		w.WriteString(`" rel="nofollow ugc noreferrer">`)
	} else {
		w.WriteString("</a>")
	}
}

func overview(description string) (template.HTML, error) {
	var out bytes.Buffer
	if err := overviewMarkdown.Convert([]byte(description), &out); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil
}
