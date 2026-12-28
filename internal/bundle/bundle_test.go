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

const catalog = `schema: 2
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
		{"newer schema", "schema: 2", "schema: 3\nnew_field: x", "uses schema 3"},
		{"bad version", "1.0.0", "next", "not of the form"},
		{"default outside values", "default: a", "default: c", "not one of its values"},
		{"control characters", "title: Go", `title: "\e]52;c;eA==\a"`, "cannot be printed"},
		{"control characters in a name", "values: [a, b]", `values: [a, "b\e"]`, "not a valid name"},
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
		{"huge file", "go/hexagonal/x.tmpl", strings.Repeat("x", 2<<20), "larger than"},
		{"huge output", "go/hexagonal/x.tmpl", strings.Repeat("[[ .Module ]]", 1000), "larger than"},
		{"bare git repository", "go/hexagonal/docs/HEAD.tmpl", "x", "is not allowed"},
		{"variable", "go/hexagonal/x.tmpl", "[[ $x := .Name ]]", "only use values and conditions"},
		{"variable in a condition", "go/hexagonal/x.tmpl", "[[ if $x := .Name ]][[ end ]]", "only use values and conditions"},
		{"long path", "go/hexagonal/" + strings.Repeat("x", 250) + ".tmpl", "x", "is too long"},
		{"loop", "go/hexagonal/x.tmpl", "[[ range 9 ]]x[[ end ]]", "only use values and conditions"},
		{"loop in a condition", "go/hexagonal/x.tmpl", "[[ if .Name ]][[ else ]][[ range 9 ]]x[[ end ]][[ end ]]", "only use values and conditions"},
		{"nested template", "go/hexagonal/x.tmpl", `[[ define "a" ]]x[[ end ]]`, "may not define others"},
		{"built text", "go/hexagonal/x.tmpl", `[[ print .Name .Name ]]`, "print is not available"},
		{"broken template", "go/hexagonal/x.tmpl", "[[ if ]]", "missing value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := open(t, map[string]string{tt.file: tt.content})
			data := bundle.Data{Name: "orders", Architecture: "hexagonal", Options: map[string]string{}, Module: strings.Repeat("m", 2000)}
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
		files[fmt.Sprintf("go/hexagonal/%d.tmpl", i)] = strings.Repeat("x", 1_000_000)
	}
	if _, err := open(t, files).Render("go", bundle.Data{Architecture: "hexagonal"}); err == nil || !strings.Contains(err.Error(), "take or produce more than") {
		t.Errorf("err = %v", err)
	}
}

func TestRenderLimitsInput(t *testing.T) {
	silent, many := map[string]string{}, map[string]string{}
	for i := range 20 {
		silent[fmt.Sprintf("go/hexagonal/%d.tmpl", i)] = "[[ if .Docker ]]" + strings.Repeat("x", 1_000_000) + "[[ end ]]"
	}
	for i := range 1001 {
		many[fmt.Sprintf("go/hexagonal/%d.tmpl", i)] = ""
	}
	for want, files := range map[string]map[string]string{"take or produce more than": silent, "more than 1000 templates": many} {
		if _, err := open(t, files).Render("go", bundle.Data{Architecture: "hexagonal"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
}

func TestRenderAllowsDirectoryNamedHead(t *testing.T) {
	b := open(t, map[string]string{"go/hexagonal/cmd/__name__/main.go.tmpl": "x"})
	if _, err := b.Render("go", bundle.Data{Name: "head", Architecture: "hexagonal"}); err != nil {
		t.Error(err)
	}
}

func TestCheckClashes(t *testing.T) {
	tests := map[string]struct {
		files []string
		want  string
	}{
		"none":                       {[]string{"a", "b/a", "b/c"}, ""},
		"case":                       {[]string{"README.md", "readme.md"}, "differ only in case"},
		"file and directory":         {[]string{"x", "x/y/z"}, "needs a directory"},
		"file and directory by case": {[]string{"README.md", "README.MD/x"}, "needs a directory"},
	}
	for name, tt := range tests {
		files := map[string][]byte{}
		for _, file := range tt.files {
			files[file] = nil
		}
		err := bundle.CheckClashes(files)
		if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: err = %v, want %q", name, err, tt.want)
		}
	}
}

func TestOpenSkipsLanguagesItCannotCheck(t *testing.T) {
	data := catalog + "  cobol:\n    title: COBOL\n    architectures: {hexagonal: x}\n"
	b, err := bundle.Open(fstest.MapFS{"bundle.yaml": {Data: []byte(data)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Catalog.Language("cobol"); err == nil {
		t.Error("a language without a check is offered")
	}
	if _, err := b.Catalog.Language("go"); err != nil {
		t.Error(err)
	}
}
