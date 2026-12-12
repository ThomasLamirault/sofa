package webui

import (
	"io/fs"
	"testing"
)

func TestFSIncludesEmbeddedBundlePlaceholder(t *testing.T) {
	staticFS, err := FS()
	if err != nil {
		t.Fatalf("FS() error = %v", err)
	}

	if _, err := fs.Stat(staticFS, ".gitkeep"); err != nil {
		t.Fatalf("embedded bundle placeholder is unavailable: %v", err)
	}
}
