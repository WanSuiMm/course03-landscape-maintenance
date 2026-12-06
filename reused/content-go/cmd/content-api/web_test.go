package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommunityWebKeepsSearchOnTheAPIOrigin(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"index.html", "app.js", "styles.css", "private.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/search" {
			fmt.Fprint(w, r.URL.Query().Get("q"))
			return
		}
		http.NotFound(w, r)
	})
	handler, err := serveCommunityWeb(api, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/", "index.html"},
		{"/assets/app.js", "app.js"},
		{"/assets/styles.css", "styles.css"},
		{"/v1/search?q=weekend", "weekend"},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != tc.want {
			t.Errorf("%s: status=%d body=%q, want 200 %q", tc.path, res.Code, res.Body.String(), tc.want)
		}
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/assets/private.txt", nil))
	if res.Code != http.StatusNotFound {
		t.Fatalf("unlisted web asset returned status %d", res.Code)
	}
}
