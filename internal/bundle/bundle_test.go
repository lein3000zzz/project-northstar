package bundle_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/templates"
)

const catalog = `schema: 1
version: 1.0.0
languages:
  go:
    title: Go
    architectures: {hexagonal: "", layered: ""}
    options:
      http: {title: HTTP, default: a, values: [a, b]}
`

func open(t *testing.T, files map[string]string) *bundle.Bundle {
	t.Helper()
	fsys := fstest.MapFS{"bundle.yaml": {Data: []byte(catalog)}}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	b, err := bundle.Open(fsys)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEmbeddedBundleOpens(t *testing.T) {
	if _, err := bundle.Open(templates.FS); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"newer schema", "schema: 1", "schema: 2\nnew_field: x", "uses schema 2"},
		{"bad version", "1.0.0", "next", "not of the form"},
		{"default outside values", "default: a", "default: c", "not one of its values"},
		{"unknown field", "title: Go", "titel: Go", "field titel not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := strings.Replace(catalog, tt.old, tt.new, 1)
			_, err := bundle.Open(fstest.MapFS{"bundle.yaml": {Data: []byte(data)}})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestRender(t *testing.T) {
	b := open(t, map[string]string{
		"go/_shared/both.tmpl":               "shared",
		"go/_shared/dropped.tmpl":            "shared",
		"go/_shared/cmd/__name__/x.tmpl":     "[[ .Name ]] ${{ kept }}\n\n\n",
		"go/hexagonal/both.tmpl":             "specific",
		"go/hexagonal/dropped.tmpl":          "[[ if .Docker ]]x[[ end ]]\n",
		"go/layered/other-architecture.tmpl": "x",
	})
	files, err := b.Render("go", bundle.Data{Name: "orders", Architecture: "hexagonal"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"both": "specific\n", "cmd/orders/x": "orders ${{ kept }}\n"}
	if len(files) != len(want) {
		t.Errorf("rendered %d files, want %d: %v", len(files), len(want), files)
	}
	for name, content := range want {
		if string(files[name]) != content {
			t.Errorf("%s = %q, want %q", name, files[name], content)
		}
	}
}

func TestRenderRejects(t *testing.T) {
	tests := []struct{ name, file, content, want string }{
		{"file without suffix", "go/hexagonal/x", "x", "must end in .tmpl"},
		{"unknown option", "go/hexagonal/x.tmpl", "[[ .Options.nope ]]", "nope"},
		{"unknown value", "go/hexagonal/x.tmpl", "[[ .Nope ]]", "Nope"},
		{"parent directory", "go/hexagonal/...tmpl", "x", "not inside the project"},
		{"git configuration", "go/hexagonal/.git/config.tmpl", "x", "is not allowed"},
		{"git configuration in capitals", "go/hexagonal/sub/.GIT/config.tmpl", "x", "is not allowed"},
		{"trailing dot", "go/hexagonal/.git./config.tmpl", "x", "is not allowed"},
		{"backslash", `go/hexagonal/.git\config.tmpl`, "x", "output path"},
		{"huge file", "go/hexagonal/x.tmpl", `[[ printf "%2000000s" "" ]]`, "larger than"},
		{"broken template", "go/hexagonal/x.tmpl", "[[ if ]]", "missing value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := open(t, map[string]string{tt.file: tt.content})
			data := bundle.Data{Name: "orders", Architecture: "hexagonal", Options: map[string]string{}}
			if _, err := b.Render("go", data); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestResolveOptions(t *testing.T) {
	lang, err := open(t, nil).Catalog.Language("go")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := lang.ResolveOptions(nil); err != nil || got["http"] != "a" {
		t.Errorf("defaults = %v, %v", got, err)
	}
	if got, err := lang.ResolveOptions(map[string]string{"http": "b"}); err != nil || got["http"] != "b" {
		t.Errorf("chosen = %v, %v", got, err)
	}
	for _, chosen := range []map[string]string{{"http": "c"}, {"db": "a"}} {
		if _, err := lang.ResolveOptions(chosen); err == nil {
			t.Errorf("%v was accepted", chosen)
		}
	}
}

func TestRenderRejectsSymlink(t *testing.T) {
	b, err := bundle.Open(fstest.MapFS{
		"bundle.yaml":         {Data: []byte(catalog)},
		"go/hexagonal/x.tmpl": {Data: []byte("elsewhere"), Mode: fs.ModeSymlink},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Render("go", bundle.Data{Architecture: "hexagonal"}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("err = %v", err)
	}
}

func TestRenderLimitsTotalSize(t *testing.T) {
	files := map[string]string{}
	for i := range 20 {
		files[fmt.Sprintf("go/hexagonal/%d.tmpl", i)] = `[[ printf "%1000000s" "x" ]]`
	}
	if _, err := open(t, files).Render("go", bundle.Data{Architecture: "hexagonal"}); err == nil || !strings.Contains(err.Error(), "produce more than") {
		t.Errorf("err = %v", err)
	}
}
