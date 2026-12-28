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
	var stdout bytes.Buffer
	if err := run([]string{"templates", "-published", out, "-out", out}, nil, &stdout); err != nil {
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
	if err := run([]string{"templates", "-published", out, "-out", again}, nil, &stdout); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(again)
	if err != nil || len(entries) != 0 || !strings.HasSuffix(stdout.String(), "already published\n") {
		t.Errorf("publishing twice: stdout %q, files %v, err %v", stdout.String(), entries, err)
	}
}

func flat(version, content string) fstest.MapFS {
	return fstest.MapFS{
		"bundle.yaml":    {Data: []byte("schema: 2\nversion: " + version + "\nlanguages: {go: {title: Go, architectures: {flat: x}}}\n")},
		"go/flat/x.tmpl": {Data: []byte(content)},
	}
}

// upload packs the templates and adds the result to the published files.
func upload(t *testing.T, published fstest.MapFS, version, content string) {
	t.Helper()
	p, err := pack(flat(version, content), published)
	if err != nil {
		t.Fatal(err)
	}
	if p.archive != nil {
		published[p.entry.File()] = &fstest.MapFile{Data: p.archive}
	}
	if p.index != nil {
		published[fetch.IndexFile] = &fstest.MapFile{Data: p.index}
	}
}

func TestPackProtectsPublishedVersions(t *testing.T) {
	published := fstest.MapFS{}
	upload(t, published, "1.1.0", "a")
	onlyIndex := fstest.MapFS{fetch.IndexFile: published[fetch.IndexFile]} // what CI looks at
	for name, files := range map[string]fstest.MapFS{"all files": published, "only the index": onlyIndex} {
		if _, err := pack(flat("1.1.0", "b"), files); err == nil || !strings.Contains(err.Error(), "raise the version") {
			t.Errorf("%s, changed content: err = %v", name, err)
		}
		if _, err := pack(flat("1.0.0", "a"), files); err == nil || !strings.Contains(err.Error(), "older than") {
			t.Errorf("%s, older version: err = %v", name, err)
		}
	}
	upload(t, published, "1.2.0", "b")
	index, err := fetch.ParseIndex(published[fetch.IndexFile].Data)
	if err != nil || len(index.Bundles) != 2 {
		t.Errorf("index = %+v, %v, want both versions", index, err)
	}

	published[fetch.IndexFile] = &fstest.MapFile{Data: []byte("<html>")}
	if _, err := pack(flat("1.3.0", "c"), published); err == nil {
		t.Error("a broken index was replaced")
	}
}

func TestPackRepairsInterruptedUploads(t *testing.T) {
	published := fstest.MapFS{}
	upload(t, published, "1.1.0", "a")
	before := published[fetch.IndexFile]
	upload(t, published, "1.2.0", "b")
	want := published[fetch.IndexFile].Data

	for name, index := range map[string]*fstest.MapFile{"lost index": nil, "old index": before} {
		delete(published, fetch.IndexFile)
		if index != nil {
			published[fetch.IndexFile] = index
		}
		p, err := pack(flat("1.2.0", "b"), published)
		if err != nil || p.archive != nil || !bytes.Equal(p.index, want) {
			t.Errorf("%s: archive again: %v, index %s, err %v", name, p.archive != nil, p.index, err)
		}
	}
}

func TestPackRejectsDamagedArchives(t *testing.T) {
	published := fstest.MapFS{}
	upload(t, published, "1.1.0", "a")
	delete(published, fetch.IndexFile)
	published["templates-1.1.0.zip"].Data = published["templates-1.1.0.zip"].Data[:50]
	if _, err := pack(flat("1.2.0", "b"), published); err == nil || !strings.Contains(err.Error(), "is damaged") {
		t.Errorf("err = %v", err)
	}
}
