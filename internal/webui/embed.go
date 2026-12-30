// Package webui embeds the compiled frontend SPA bundle (internal/webui/dist)
// into the single Faro server binary. On a clean checkout before `make web-build`,
// dist/.gitkeep keeps `go:embed` compiling so `go test ./...` always works.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFiles embed.FS

// DistFS returns the embedded filesystem rooted at internal/webui/dist.
func DistFS() (fs.FS, error) {
	return fs.Sub(distFiles, "dist")
}
