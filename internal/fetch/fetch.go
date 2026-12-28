// Package fetch downloads template bundles published after this version of the
// tool was released.
//
// Each bundle format has a release of its own that holds every bundle of that
// format and an index of them, so a tool only ever sees what it understands.
package fetch

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"golang.org/x/mod/semver"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
)

const (
	releases = "https://github.com/lein3000zzz/project-northstar/releases/download/templates-schema-"

	// IndexFile lists the published bundles.
	IndexFile = "index.json"

	maxIndexBytes  = 1 << 20
	maxBundleBytes = 8 << 20
)

// ErrUnknownVersion means the requested bundle was never published.
var ErrUnknownVersion = errors.New("no such template version")

// Index is the content of the index file.
type Index struct {
	Schema  int     `json:"schema"`
	Bundles []Entry `json:"bundles"`
}

// Entry is one published bundle.
type Entry struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// File returns the name of the bundle's archive.
func (e Entry) File() string { return "templates-" + e.Version + ".zip" }

var (
	versionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	sumPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseIndex reads and validates an index.
func ParseIndex(data []byte) (Index, error) {
	var index Index
	if err := json.Unmarshal(data, &index); err != nil {
		return Index{}, fmt.Errorf("parse template index: %w", err)
	}
	if index.Schema != bundle.Schema {
		return Index{}, fmt.Errorf("template index has schema %d, want %d", index.Schema, bundle.Schema)
	}
	for _, entry := range index.Bundles {
		// The version becomes part of a URL.
		if !versionPattern.MatchString(entry.Version) || !sumPattern.MatchString(entry.SHA256) {
			return Index{}, fmt.Errorf("template index has a malformed entry %q", entry.Version)
		}
	}
	return index, nil
}

// Newest returns the bundle with the highest version.
func (i Index) Newest() (Entry, bool) {
	if len(i.Bundles) == 0 {
		return Entry{}, false
	}
	return slices.MaxFunc(i.Bundles, func(a, b Entry) int { return Compare(a.Version, b.Version) }), true
}

// Find returns the bundle with exactly this version.
func (i Index) Find(version string) (Entry, error) {
	for _, entry := range i.Bundles {
		if entry.Version == version {
			return entry, nil
		}
	}
	return Entry{}, fmt.Errorf("%w: %s", ErrUnknownVersion, version)
}

// Compare orders two bundle versions.
func Compare(a, b string) int { return semver.Compare("v"+a, "v"+b) }

// Source is a place that bundles are downloaded from.
type Source struct {
	URL    string // of the directory that holds the index
	Client *http.Client
	// Cache is a directory for downloaded bundles, or empty for none.
	Cache string
}

// Default returns the project's own releases.
func Default() Source {
	source := Source{
		URL: releases + strconv.Itoa(bundle.Schema),
		Client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" {
					return errors.New("refusing a redirect to an unencrypted address")
				}
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
	if dir, err := os.UserCacheDir(); err == nil {
		source.Cache = filepath.Join(dir, "northstar", "templates")
	}
	return source
}

// Index downloads the list of published bundles.
func (s Source) Index(ctx context.Context) (Index, error) {
	data, err := s.get(ctx, IndexFile, maxIndexBytes)
	if err != nil {
		return Index{}, err
	}
	return ParseIndex(data)
}

// Bundle returns the files of a bundle, from the cache if possible. The
// content always matches the checksum in entry.
func (s Source) Bundle(ctx context.Context, entry Entry) (fs.FS, error) {
	cached := ""
	if s.Cache != "" {
		cached = filepath.Join(s.Cache, entry.SHA256+".zip")
		if data, err := os.ReadFile(cached); err == nil && sum(data) == entry.SHA256 { // #nosec G304 -- the name is a validated checksum
			return open(data)
		}
	}
	data, err := s.get(ctx, entry.File(), maxBundleBytes)
	if err != nil {
		return nil, err
	}
	if got := sum(data); got != entry.SHA256 {
		return nil, fmt.Errorf("%s does not match its checksum: got %s, want %s", entry.File(), got, entry.SHA256)
	}
	if cached != "" {
		_ = store(cached, data) // Only costs another download next time.
	}
	return open(data)
}

func open(data []byte) (fs.FS, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open template bundle: %w", err)
	}
	return archive, nil
}

func sum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s Source) get(ctx context.Context, file string, limit int64) (data []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/"+file, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "northstar")
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", file, resp.Status)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", file, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s: larger than %d bytes", file, limit)
	}
	return data, nil
}

// store writes the file in one step, so that a parallel run never reads half
// of it.
func store(name string, data []byte) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return err
	}
	_, err = temp.Write(data)
	if err = errors.Join(err, temp.Close()); err == nil {
		err = os.Rename(temp.Name(), name)
	}
	if err != nil {
		_ = os.Remove(temp.Name())
	}
	return err
}
