// Package web embeds the pre-built Tetik2 web console static assets so `go build`
// does not require Node or npm.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist returns the embedded production build rooted at web/dist.
func Dist() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
