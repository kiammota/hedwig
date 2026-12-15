package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const modulePrefix = "hedwig/internal/"

func TestLayeredArchitectureImports(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		f, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}

		pkgDir := filepath.ToSlash(filepath.Dir(path))
		for _, imp := range f.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if !isAllowedImport(pkgDir, impPath) {
				t.Errorf("layering violation in %s (%s): forbidden import %q", path, pkgDir, impPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}

func isStdlib(imp string) bool {
	return !strings.Contains(imp, ".") && !strings.HasPrefix(imp, modulePrefix)
}

func isAllowedImport(pkgDir, imp string) bool {
	if isStdlib(imp) {
		return true
	}
	switch {
	case pkgDir == "core":
		// The domain core may use its isolated, standard-library-only I-Regexp
		// generator. No other internal or third-party dependency is allowed.
		return imp == "hedwig/internal/core/iregexp"
	case pkgDir == "core/iregexp":
		// Keep the generator as a leaf package: standard library only.
		return false
	case pkgDir == "store/memory":
		return imp == "hedwig/internal/core"
	case pkgDir == "store/mongo":
		return imp == "hedwig/internal/core" || strings.HasPrefix(imp, "go.mongodb.org/mongo-driver/v2/")
	case pkgDir == "delivery/catalog":
		return imp == "hedwig/internal/core" || imp == "go.yaml.in/yaml/v3"
	case pkgDir == "delivery/email":
		return imp == "hedwig/internal/core" || imp == "github.com/wneessen/go-mail"
	case pkgDir == "delivery/whatsapp/meta" || pkgDir == "delivery/whatsapp/evolution":
		return imp == "hedwig/internal/core"
	case pkgDir == "gateway":
		return imp == "hedwig/internal/core" || imp == "hedwig/internal/delivery/whatsapp/meta" || imp == "hedwig/internal/delivery/whatsapp/evolution"
	case pkgDir == "config":
		return imp == "hedwig/internal/core"
	default:
		return false
	}
}
