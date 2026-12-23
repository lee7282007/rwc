package pluginhost

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const pluginsPkg = "github.com/lee7282007/rwc/server/plugins/"

// TestTheCoreNeverImportsAPlugin holds the design's first rule: the core
// does not depend on any plugin, and plugins not on each other. Only
// package main, which wires the node together, imports plugins (to
// register them).
func TestTheCoreNeverImportsAPlugin(t *testing.T) {
	server, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	err = filepath.WalkDir(server, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		if f.Name.Name == "main" {
			return nil
		}
		rel, _ := filepath.Rel(server, path)
		rel = filepath.ToSlash(rel)
		own := "" // the plugin this file belongs to, "" for the core
		if strings.HasPrefix(rel, "plugins/") {
			own = strings.SplitN(strings.TrimPrefix(rel, "plugins/"), "/", 2)[0]
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !strings.HasPrefix(p, pluginsPkg) {
				continue
			}
			other := strings.SplitN(strings.TrimPrefix(p, pluginsPkg), "/", 2)[0]
			switch {
			case own == "":
				t.Errorf("%s: the core imports plugin %s", rel, p)
			case other != own:
				t.Errorf("%s: plugin %s imports plugin %s", rel, own, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Fatalf("only %d files looked at: walked the wrong folder?", checked)
	}
}
