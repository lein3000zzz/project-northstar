// Command release does the parts of a release that need care: choosing the next
// version and packing the templates. The release workflow runs it.
package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lein3000zzz/project-northstar/internal/fetch"
	"github.com/lein3000zzz/project-northstar/templates"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const usage = "usage: release next-version [-last v1.2.3] < commits\n" +
	"       release templates -published directory [-out directory]"

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "next-version":
		last := flags.String("last", "", "the last released version, empty if there is none")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		commits, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		next, err := nextVersion(*last, string(commits))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, next)
		return err
	case "templates":
		published := flags.String("published", "", "directory with the published files, if any")
		out := flags.String("out", "", "where to write the new files, empty to only check")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return publishTemplates(templates.FS, os.DirFS(*published), *out, stdout)
	default:
		return fmt.Errorf("%s", usage)
	}
}

// publishTemplates writes the files that need uploading to out. It fails if the
// current version was published with other content.
func publishTemplates(files, published fs.FS, out string, stdout io.Writer) error {
	p, err := pack(files, published)
	if err != nil {
		return err
	}
	if out != "" {
		if err := os.MkdirAll(out, 0o750); err != nil {
			return err
		}
		for name, data := range map[string][]byte{p.entry.File(): p.archive, fetch.IndexFile: p.index} {
			if data == nil {
				continue
			}
			if err := os.WriteFile(filepath.Join(out, name), data, 0o600); err != nil {
				return err
			}
		}
	}
	state := "are already published"
	if p.archive != nil {
		state = "are new"
	}
	_, err = fmt.Fprintf(stdout, "templates %s %s\n", p.entry.Version, state)
	return err
}
