package gateway

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func consoleDirectory() string {
	if configured := strings.TrimSpace(os.Getenv("HEDWIG_CONSOLE_DIR")); configured != "" {
		return configured
	}

	candidates := []string{
		filepath.Join("..", "console"),
		"console",
	}
	if _, source, _, ok := runtime.Caller(0); ok {
		candidates = append(candidates, filepath.Join(filepath.Dir(source), "..", "..", "..", "console"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return candidates[0]
}

func newConsoleStaticHandler() http.Handler {
	root := http.Dir(consoleDirectory())
	fileServer := http.FileServer(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hedwig/console" || r.URL.Path == "/hedwig/console/" || r.URL.Path == "/hedwig/console/index.html" {
			http.ServeFile(w, r, filepath.Join(consoleDirectory(), "index.html"))
			return
		}
		http.StripPrefix("/hedwig/console/assets/", fileServer).ServeHTTP(w, r)
	})
}
