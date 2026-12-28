package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/fetch"
	"github.com/lein3000zzz/project-northstar/templates"
)

// How long downloads may take in total. Newer templates are nice to have, a
// pinned version is worth waiting for.
const (
	newestTimeout = 5 * time.Second
	pinnedTimeout = 30 * time.Second
)

// loadTemplates returns the bundle to generate from.
//
// By default that is the newest published bundle, or the built-in one if it is
// at least as new or the other cannot be had, for the returned reason. A pinned
// version is used exactly or not at all.
func loadTemplates(ctx context.Context, source fetch.Source, pinned string, offline bool) (b *bundle.Bundle, reason, err error) {
	builtIn, err := bundle.Open(templates.FS)
	if err != nil {
		return nil, nil, err
	}
	version := builtIn.Catalog.Version
	if pinned == version || (offline && pinned == "") {
		return builtIn, nil, nil
	}
	if offline {
		return nil, nil, fmt.Errorf("templates %s are not built in; only %s is available with --offline", pinned, version)
	}

	parent := ctx
	limit := newestTimeout
	if pinned != "" {
		limit = pinnedTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	b, err = fetchTemplates(ctx, source, pinned, version)
	switch {
	case err == nil && b == nil:
		return builtIn, nil, nil
	case err == nil:
		return b, nil, nil
	case parent.Err() != nil:
		return nil, nil, lein.ErrCancelled
	case pinned != "":
		return nil, nil, fmt.Errorf("get templates %s: %w", pinned, err)
	default:
		return builtIn, err, nil
	}
}

// loadTemplates shows a person that something is going on meanwhile.
func (env environment) loadTemplates(ctx context.Context, pinned string, offline, quiet bool) (b *bundle.Bundle, reason, err error) {
	if env.asker != nil && !offline && !quiet {
		const text = "Looking for newer templates"
		if _, plain := env.asker.(plainAsker); plain {
			env.ui.Log(text)
		} else {
			loading := env.ui.Loading(text)
			defer loading.Done()
		}
	}
	return loadTemplates(ctx, env.source, pinned, offline)
}

// fetchTemplates returns the pinned bundle, or the newest if it is newer than
// the built-in version. Otherwise it returns nil.
func fetchTemplates(ctx context.Context, source fetch.Source, pinned, builtIn string) (*bundle.Bundle, error) {
	index, err := source.Index(ctx)
	if err != nil {
		return nil, err
	}
	var entry fetch.Entry
	if pinned != "" {
		if entry, err = index.Find(pinned); err != nil {
			return nil, err
		}
	} else {
		newest, ok := index.Newest()
		if !ok || fetch.Compare(newest.Version, builtIn) <= 0 {
			return nil, nil
		}
		entry = newest
	}
	files, err := source.Bundle(ctx, entry)
	if err != nil {
		return nil, err
	}
	b, err := bundle.Open(files)
	if err != nil {
		return nil, err
	}
	if b.Catalog.Version != entry.Version {
		return nil, errors.New("the bundle says it is version " + b.Catalog.Version + ", but it was published as " + entry.Version)
	}
	return b, nil
}
