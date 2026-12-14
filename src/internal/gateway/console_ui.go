package gateway

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed console
var consoleAssetsFS embed.FS

func newConsoleStaticHandler() http.Handler {
	sub, err := fs.Sub(consoleAssetsFS, "console")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hedwig/console" || r.URL.Path == "/hedwig/console/" || r.URL.Path == "/hedwig/console/index.html" {
			data, readErr := fs.ReadFile(sub, "index.html")
			if readErr != nil {
				http.Error(w, "console unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
		http.StripPrefix("/hedwig/console/assets/", fileServer).ServeHTTP(w, r)
	})
}
