package fetch

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const zeros = "0000000000000000000000000000000000000000000000000000000000000000"

func TestParseIndexRejects(t *testing.T) {
	for name, data := range map[string]string{
		"not JSON":     "<html>",
		"other schema": `{"schema":1}`,
		"path":         `{"schema":2,"bundles":[{"version":"../../x","sha256":"` + zeros + `"}]}`,
		"bad checksum": `{"schema":2,"bundles":[{"version":"1.0.0","sha256":"abc"}]}`,
	} {
		if _, err := ParseIndex([]byte(data)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func archive(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBundleCache(t *testing.T) {
	data := archive(t, "a.txt", "hello")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/templates-1.2.3.zip" {
			t.Errorf("requested %s", r.URL.Path)
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	source := Source{URL: server.URL, Client: server.Client(), Cache: filepath.Join(t.TempDir(), "cache")}
	entry := Entry{Version: "1.2.3", SHA256: sum(data)}

	get := func(step string, wantRequests int) {
		t.Helper()
		files, err := source.Bundle(t.Context(), entry)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got, err := fs.ReadFile(files, "a.txt"); err != nil || string(got) != "hello" {
			t.Errorf("%s: read %q, %v", step, got, err)
		}
		if requests != wantRequests {
			t.Errorf("%s: %d requests, want %d", step, requests, wantRequests)
		}
	}
	get("first", 1)
	get("cached", 1)
	if err := os.WriteFile(filepath.Join(source.Cache, entry.SHA256+".zip"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	get("damaged cache", 2)
	get("repaired cache", 2)
}

func TestDownloadLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxIndexBytes+1))
	}))
	defer server.Close()
	_, err := Source{URL: server.URL, Client: server.Client()}.Index(t.Context())
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v", err)
	}
}

func TestDefaultRefusesUnencryptedRedirect(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
	if err := Default().Client.CheckRedirect(req, nil); err == nil {
		t.Error("the redirect was accepted")
	}
}
