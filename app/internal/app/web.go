package app

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// serveWebDir serves the built dashboard from a directory. The SPA is
// hash-routed, so the only deep request is a static asset; a miss without an
// extension falls back to index.html, and a directory is never listed.
func serveWebDir(root string, w http.ResponseWriter, r *http.Request) {
	http.FileServer(spaFiles{root: http.Dir(root)}).ServeHTTP(w, r)
}

type spaFiles struct {
	root http.FileSystem
}

func (s spaFiles) Open(name string) (http.File, error) {
	file, err := s.root.Open(name)
	if err != nil {
		if strings.HasSuffix(name, "/") {
			return nil, err
		}
		return s.fallback(name, err)
	}
	info, statErr := file.Stat()
	if statErr != nil {
		_ = file.Close()
		return s.fallback(name, statErr)
	}
	if !info.IsDir() {
		return file, nil
	}
	if name == "/" {
		// FileServer looks up index.html itself for the root.
		return file, nil
	}
	_ = file.Close()
	return nil, fs.ErrNotExist
}

func (s spaFiles) fallback(name string, cause error) (http.File, error) {
	if path.Ext(name) != "" {
		return nil, cause
	}
	return s.root.Open("/index.html")
}
