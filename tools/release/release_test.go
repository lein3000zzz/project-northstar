package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/fetch"
	"github.com/lein3000zzz/project-northstar/templates"
)

func TestNextVersion(t *testing.T) {
	tests := []struct {
		name, last string
		commits    []string
		want       string
	}{
		{"first release", "", []string{"chore: set up"}, "v0.1.0"},
		{"feature", "v0.1.3", []string{"fix: a", "feat(cli): b", "docs: c"}, "v0.2.0"},
		{"fix", "v0.1.3", []string{"fix: a", "chore: b"}, "v0.1.4"},
		{"two digits", "v0.9.9", []string{"feat: a"}, "v0.10.0"},
		{"nothing to release", "v0.1.3", []string{"docs: a", "chore: b", "Merge pull request #1 from dev"}, ""},
		{"no commits", "v0.1.3", nil, ""},
		{"breaking before 1.0", "v0.1.3", []string{"feat!: a"}, "v0.2.0"},
		{"breaking", "v1.2.3", []string{"refactor(cli)!: a"}, "v2.0.0"},
		{"breaking footer", "v1.2.3", []string{"fix: a\n\nWhy.\n\nBREAKING CHANGE: b"}, "v2.0.0"},
		{"breaking only mentioned", "v1.2.3", []string{"fix: a\n\nThis is not a BREAKING CHANGE: b"}, "v1.2.4"},
		{"type inside a body", "v1.2.3", []string{"docs: a\n\nfeat: not a header"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := nextVersion(tt.last, strings.Join(tt.commits, "\x00"))
			if err != nil || got != tt.want {
				t.Errorf("next = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
	if _, err := nextVersion("templates-schema-1", ""); err == nil {
		t.Error("a tag that is not a version was accepted")
	}
}

// Publishes the real templates and downloads them the way init does.
func TestPublishedTemplatesCanBeFetched(t *testing.T) {
	out := t.TempDir()
	index := filepath.Join(out, "index.json")
	var stdout bytes.Buffer
	if err := run([]string{"templates", "-index", index, "-out", out}, nil, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(stdout.String(), "are new\n") {
		t.Errorf("stdout = %q", stdout.String())
	}

	server := httptest.NewServer(http.FileServer(http.Dir(out)))
	defer server.Close()
	source := fetch.Source{URL: server.URL, Client: server.Client()}
	published, err := source.Index(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	newest, ok := published.Newest()
	if !ok {
		t.Fatal("the index is empty")
	}
	files, err := source.Bundle(t.Context(), newest)
	if err != nil {
		t.Fatal(err)
	}
	fetched, err := bundle.Open(files)
	if err != nil {
		t.Fatal(err)
	}
	builtIn, err := bundle.Open(templates.FS)
	if err != nil {
		t.Fatal(err)
	}
	data := bundle.Data{
		Name: "orders", Module: "example.com/orders", Architecture: "hexagonal", Guard: "full",
		Options: map[string]string{"http": "fasthttp"}, Example: true, Templates: "1.0.0", Northstar: "v1.0.0",
	}
	want, err := builtIn.Render("go", data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fetched.Render("go", data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Errorf("rendered %d files, want %d", len(got), len(want))
	}
	for name := range want {
		if !bytes.Equal(got[name], want[name]) {
			t.Errorf("%s differs", name)
		}
	}

	stdout.Reset()
	again := filepath.Join(t.TempDir(), "again")
	if err := run([]string{"templates", "-index", index, "-out", again}, nil, &stdout); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(again); err == nil || !strings.HasSuffix(stdout.String(), "already published\n") {
		t.Errorf("publishing twice: stdout %q, output directory exists: %v", stdout.String(), err == nil)
	}
}

func TestPackProtectsPublishedVersions(t *testing.T) {
	files := func(version, content string) fstest.MapFS {
		return fstest.MapFS{
			"bundle.yaml":    {Data: []byte("schema: 1\nversion: " + version + "\nlanguages: {go: {title: Go, architectures: {flat: x}}}\n")},
			"go/flat/x.tmpl": {Data: []byte(content)},
		}
	}
	first, err := pack(files("1.1.0", "a"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack(files("1.1.0", "b"), first.index); err == nil || !strings.Contains(err.Error(), "raise the version") {
		t.Errorf("changed content: err = %v", err)
	}
	if _, err := pack(files("1.0.0", "a"), first.index); err == nil || !strings.Contains(err.Error(), "older than") {
		t.Errorf("older version: err = %v", err)
	}
	second, err := pack(files("1.2.0", "b"), first.index)
	if err != nil {
		t.Fatal(err)
	}
	index, err := fetch.ParseIndex(second.index)
	if err != nil || len(index.Bundles) != 2 {
		t.Errorf("index = %+v, %v, want both versions", index, err)
	}
	if _, err := pack(files("1.3.0", "c"), []byte("<html>")); err == nil {
		t.Error("a broken index was replaced")
	}
}
