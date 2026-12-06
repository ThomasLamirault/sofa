package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

func FS() (fs.FS, error) {
	if _, err := fs.Stat(distFS, "dist/generated/index.html"); err == nil {
		return fs.Sub(distFS, "dist/generated")
	}
	return fs.Sub(distFS, "dist")
}
