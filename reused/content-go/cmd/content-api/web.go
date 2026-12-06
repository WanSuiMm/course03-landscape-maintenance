package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// Serve the same-origin React client without exposing other files in webRoot.
func serveCommunityWeb(api http.Handler, webRoot string) (http.Handler, error) {
	mux := http.NewServeMux()
	for _, asset := range []struct{ pattern, filename string }{
		{"GET /{$}", "index.html"},
		{"GET /assets/app.js", "app.js"},
		{"GET /assets/styles.css", "styles.css"},
	} {
		path := filepath.Join(webRoot, asset.filename)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("--web-root must contain the built web asset %s", asset.filename)
		}
		mux.HandleFunc(asset.pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.ServeFile(w, r, path)
		})
	}
	mux.Handle("/", api)
	return mux, nil
}
