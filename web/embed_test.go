package webui

import (
	"io/fs"
	"testing"
)

func TestFSUsesGeneratedBuildWhenAvailable(t *testing.T) {
	staticFS, err := FS()
	if err != nil {
		t.Fatalf("FS() error = %v", err)
	}

	index, err := fs.ReadFile(staticFS, "index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}

	generatedIndex, generatedErr := fs.ReadFile(distFS, "dist/generated/index.html")
	if generatedErr == nil {
		if string(index) != string(generatedIndex) {
			t.Fatal("FS() did not return the generated frontend index")
		}
		return
	}

	fallbackIndex, err := fs.ReadFile(distFS, "dist/index.html")
	if err != nil {
		t.Fatalf("read fallback index.html: %v", err)
	}
	if string(index) != string(fallbackIndex) {
		t.Fatal("FS() did not return the fallback index when no frontend build exists")
	}
}
