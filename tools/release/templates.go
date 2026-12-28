package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/fetch"
)

type packed struct {
	entry   fetch.Entry
	archive []byte // nil if this version is already published
	index   []byte // nil if the published index is up to date
}

// pack archives the templates and brings the index up to date. published holds
// the files of the templates release, and is empty before the first one.
func pack(files, published fs.FS) (packed, error) {
	b, err := bundle.Open(files)
	if err != nil {
		return packed{}, err
	}
	archive, err := archiveOf(files)
	if err != nil {
		return packed{}, err
	}
	result := packed{entry: fetch.Entry{Version: b.Catalog.Version, SHA256: sum(archive)}}
	index, current, err := readPublished(published)
	if err != nil {
		return packed{}, err
	}
	existing, err := index.Find(result.entry.Version)
	switch {
	case errors.Is(err, fetch.ErrUnknownVersion):
		if newest, ok := index.Newest(); ok && fetch.Compare(result.entry.Version, newest.Version) < 0 {
			return packed{}, fmt.Errorf("templates %s are older than the published %s", result.entry.Version, newest.Version)
		}
		result.archive = archive
		index.Bundles = append(index.Bundles, result.entry)
	case err != nil:
		return packed{}, err
	case existing != result.entry:
		return packed{}, fmt.Errorf("the templates changed, but version %s is already published; raise the version in templates/bundle.yaml", existing.Version)
	}

	slices.SortFunc(index.Bundles, func(a, b fetch.Entry) int { return fetch.Compare(a.Version, b.Version) })
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return packed{}, err
	}
	if data = append(data, '\n'); !bytes.Equal(data, current) {
		result.index = data
	}
	return result, nil
}

// readPublished combines the published index with the published archives, so
// that an upload that stopped half way is completed by the next run.
func readPublished(published fs.FS) (index fetch.Index, current []byte, err error) {
	index = fetch.Index{Schema: bundle.Schema}
	current, err = fs.ReadFile(published, fetch.IndexFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return index, nil, err
	default:
		if index, err = fetch.ParseIndex(current); err != nil {
			return index, nil, err
		}
	}
	archives, err := fs.Glob(published, "templates-*.zip")
	if err != nil {
		return index, nil, err
	}
	for _, name := range archives {
		data, err := fs.ReadFile(published, name)
		if err != nil {
			return index, nil, err
		}
		if _, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err != nil {
			return index, nil, fmt.Errorf("published %s is damaged: %w", name, err)
		}
		version := strings.TrimSuffix(strings.TrimPrefix(name, "templates-"), ".zip")
		entry := fetch.Entry{Version: version, SHA256: sum(data)}
		existing, err := index.Find(version)
		if err != nil {
			index.Bundles = append(index.Bundles, entry)
		} else if existing != entry {
			return index, nil, fmt.Errorf("published %s does not match the published index", name)
		}
	}
	return index, current, nil
}

func sum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// archiveOf produces the same bytes for the same files every time: in order,
// without times, and uncompressed, because compressors change.
func archiveOf(files fs.FS) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
