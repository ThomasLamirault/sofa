package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:bundle
var bundleFS embed.FS

func FS() (fs.FS, error) {
	return fs.Sub(bundleFS, "bundle")
}
