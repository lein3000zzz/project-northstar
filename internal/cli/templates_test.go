package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/fetch"
	"github.com/lein3000zzz/project-northstar/templates"
)

// published serves files as a release would.
type published map[string][]byte

func (p published) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Request: req, Header: http.Header{}}
	data, ok := p[path.Base(req.URL.Path)]
	if !ok {
		resp.StatusCode, resp.Status = http.StatusNotFound, "404 Not Found"
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return resp, nil
}

// publish adds a copy of the built-in bundle under another version, with one
// edit to its catalogue or manifest template.
func (p published) publish(t *testing.T, version, old, replacement string) {
	t.Helper()
	builtIn, err := bundle.Open(templates.FS)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	err = fs.WalkDir(templates.FS, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(templates.FS, name)
		if err != nil {
			return err
		}
		if path.Base(name) == "bundle.yaml" {
			data = bytes.Replace(data, []byte("version: "+builtIn.Catalog.Version), []byte("version: "+version), 1)
		}
		if base := path.Base(name); base == "bundle.yaml" || base == "northstar.yaml.tmpl" {
			data = bytes.Replace(data, []byte(old), []byte(replacement), 1)
		}
		f, err := w.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	index := fetch.Index{Schema: bundle.Schema}
	if data, ok := p[fetch.IndexFile]; ok {
		if err := json.Unmarshal(data, &index); err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256(archive.Bytes())
	entry := fetch.Entry{Version: version, SHA256: hex.EncodeToString(digest[:])}
	index.Bundles = append(index.Bundles, entry)
	p[entry.File()] = archive.Bytes()
	if p[fetch.IndexFile], err = json.Marshal(index); err != nil {
		t.Fatal(err)
	}
}

func TestInitTemplates(t *testing.T) {
	builtIn, err := bundle.Open(templates.FS)
	if err != nil {
		t.Fatal(err)
	}
	version := builtIn.Catalog.Version

	good := published{}
	good.publish(t, "0.0.1", "", "")
	good.publish(t, "99.10.0", "", "")
	good.publish(t, "99.9.0", "", "")

	old := published{}
	old.publish(t, "0.0.1", "", "")

	// Valid in itself, but its manifest has a field this version lacks.
	future := published{}
	future.publish(t, "99.0.0", "language: go", "language: go\nfuture: true")

	corrupt := published{}
	corrupt.publish(t, "99.0.0", "", "")
	corrupt["templates-99.0.0.zip"] = append(corrupt["templates-99.0.0.zip"], 0)

	// Newer templates that dropped something the built-in ones can do.
	narrower := published{}
	narrower.publish(t, "99.0.0", "guard: [[ .Guard ]]", "guard: none")

	mislabelled := published{}
	mislabelled.publish(t, "98.0.0", "", "")
	mislabelled[fetch.IndexFile] = bytes.ReplaceAll(mislabelled[fetch.IndexFile], []byte("98.0.0"), []byte("99.0.0"))
	mislabelled["templates-99.0.0.zip"] = mislabelled["templates-98.0.0.zip"]

	tests := []struct {
		name   string
		source published
		flags  []string
		code   int
		want   string // templates version, if successful
		stderr string
	}{
		{"newest", good, nil, 0, "99.10.0", ""},
		{"pinned", good, []string{"--template-version=0.0.1"}, 0, "0.0.1", ""},
		{"pinned to the built-in version", nil, []string{"--template-version=" + version}, 0, version, ""},
		{"offline", good, []string{"--offline"}, 0, version, ""},
		{"nothing newer", old, nil, 0, version, ""},
		{"unreachable", nil, nil, 0, version, "note: could not get newer templates, using the built-in " + version},
		{"wrong checksum", corrupt, nil, 0, version, "does not match its checksum"},
		{"made for a later version", future, nil, 0, version, "do not work here, using the built-in " + version},
		{"cannot do what was asked", narrower, nil, 0, version, "do not work here, using the built-in " + version},
		{"published under a wrong version", mislabelled, nil, 0, version, "it was published as 99.0.0"},
		{"pinned with a v", good, []string{"--template-version=v0.0.1"}, 0, "0.0.1", ""},
		{"empty pin", good, []string{"--template-version="}, exitError, "", "--template-version is empty"},
		{"user error with a note", nil, []string{"--http=gin"}, exitError, "", "note: could not get newer templates"},
		{"pinned and unknown", good, []string{"--template-version=5.0.0"}, exitError, "", "no such template version"},
		{"pinned and unreachable", nil, []string{"--template-version=5.0.0"}, exitError, "", "404 Not Found"},
		{"pinned and wrong checksum", corrupt, []string{"--template-version=99.0.0"}, exitError, "", "does not match its checksum"},
		{"pinned and made for a later version", future, []string{"--template-version=99.0.0"}, exitError, "", "field future not found"},
		{"pinned and offline", good, []string{"--template-version=99.9.0", "--offline"}, exitError, "", "are not built in"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			env := testEnvironment(&stdout, &stderr)
			env.source.Client.Transport = tt.source
			code := env.run(initArgs(path.Join(t.TempDir(), "orders"), append(tt.flags, "--dry-run", "--json")...))
			if code != tt.code || !strings.Contains(stderr.String(), tt.stderr) || (tt.stderr == "" && stderr.Len() > 0) {
				t.Fatalf("exit code %d, stderr %q, want %d and %q", code, stderr.String(), tt.code, tt.stderr)
			}
			if tt.want == "" {
				return
			}
			var result initResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Templates != tt.want {
				t.Errorf("templates = %s, want %s", result.Templates, tt.want)
			}
		})
	}
}

// hangs never answers.
type hangs struct{}

func (hangs) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestCancelDuringDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	source := fetch.Source{URL: "https://templates.invalid", Client: &http.Client{Transport: hangs{}}}
	if _, _, err := loadTemplates(ctx, source, "", false); !errors.Is(err, errCancelled) {
		t.Errorf("err = %v, want %v", err, errCancelled)
	}
}

func TestSlowNetworkDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := fetch.Source{URL: "https://templates.invalid", Client: &http.Client{Transport: hangs{}}}
		start := time.Now()
		b, note, err := loadTemplates(t.Context(), source, "", false)
		if err != nil || b == nil || note == "" {
			t.Errorf("bundle %v, note %q, err %v", b, note, err)
		}
		if waited := time.Since(start); waited != newestTimeout {
			t.Errorf("waited %s, want %s", waited, newestTimeout)
		}
	})
}
