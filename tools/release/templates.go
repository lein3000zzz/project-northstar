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

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/fetch"
)

type packed struct {
	entry fetch.Entry
	// archive and index are nil if the version is already published.
	archive, index []byte
}

// pack archives the templates and adds them to the published index, which is
// empty before the first release.
func pack(files fs.FS, published []byte) (packed, error) {
	b, err := bundle.Open(files)
	if err != nil {
		return packed{}, err
	}
	archive, err := archiveOf(files)
	if err != nil {
		return packed{}, err
	}
	digest := sha256.Sum256(archive)
	entry := fetch.Entry{Version: b.Catalog.Version, SHA256: hex.EncodeToString(digest[:])}

	index := fetch.Index{Schema: bundle.Schema}
	if len(published) > 0 {
		if index, err = fetch.ParseIndex(published); err != nil {
			return packed{}, err
		}
	}
	existing, err := index.Find(entry.Version)
	switch {
	case errors.Is(err, fetch.ErrUnknownVersion):
	case err != nil:
		return packed{}, err
	case existing == entry:
		return packed{entry: entry}, nil
	default:
		return packed{}, fmt.Errorf("the templates changed, but version %s is already published; raise the version in templates/bundle.yaml", entry.Version)
	}
	if newest, ok := index.Newest(); ok && fetch.Compare(entry.Version, newest.Version) < 0 {
		return packed{}, fmt.Errorf("templates %s are older than the published %s", entry.Version, newest.Version)
	}
	index.Bundles = append(index.Bundles, entry)
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return packed{}, err
	}
	return packed{entry: entry, archive: archive, index: append(data, '\n')}, nil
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
