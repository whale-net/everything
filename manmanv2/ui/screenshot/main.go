// screenshot renders an operator page from fixture view-models (no gRPC, DB
// or auth) beside its wireframe screen and captures both with headless Chrome
// at 1440x900 in the light and night themes.
//
//	bazel run //manmanv2/ui/screenshot -- <page-key> [--out DIR]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type options struct {
	Key          string
	Out          string
	WireframeDir string
	List         bool
}

var errUsage = errors.New("usage: screenshot <page-key> [--out DIR] [--wireframes DIR] | --list")

// parseArgs accepts the page key before or after the flags.
func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	fs := flag.NewFlagSet("screenshot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.Out, "out", "", "directory the PNGs are written to (default $TMPDIR/manmanv2-screenshots)")
	fs.StringVar(&opts.WireframeDir, "wireframes", "", "wireframes-spa directory (default manmanv2/ui/design/wireframes-spa in the workspace)")
	fs.BoolVar(&opts.List, "list", false, "list registered page keys")

	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return options{}, err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
	if opts.List {
		return opts, nil
	}
	if len(positional) != 1 {
		return options{}, errUsage
	}
	opts.Key = positional[0]
	if _, ok := Lookup(opts.Key); !ok {
		return options{}, fmt.Errorf("unknown page key %q; registered: %s", opts.Key, strings.Join(Keys(), ", "))
	}
	return opts, nil
}

// resolvePaths makes relative paths relative to where `bazel run` was invoked.
func resolvePaths(opts *options) {
	wd := os.Getenv("BUILD_WORKING_DIRECTORY")
	ws := os.Getenv("BUILD_WORKSPACE_DIRECTORY")
	if opts.Out == "" {
		opts.Out = filepath.Join(os.TempDir(), "manmanv2-screenshots")
	} else if !filepath.IsAbs(opts.Out) && wd != "" {
		opts.Out = filepath.Join(wd, opts.Out)
	}
	if opts.WireframeDir == "" {
		opts.WireframeDir = filepath.Join(ws, "manmanv2", "ui", "design", "wireframes-spa")
	} else if !filepath.IsAbs(opts.WireframeDir) && wd != "" {
		opts.WireframeDir = filepath.Join(wd, opts.WireframeDir)
	}
}

func main() {
	opts, err := parseArgs(os.Args[1:], os.Stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "screenshot:", err)
		}
		os.Exit(2)
	}
	if opts.List {
		for _, k := range Keys() {
			f, _ := Lookup(k)
			fmt.Printf("%s\t%s\n", k, f.Wireframe)
		}
		return
	}
	resolvePaths(&opts)
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "screenshot:", err)
		os.Exit(1)
	}
}

// run renders, serves and captures the fixture; implemented in the next phase.
func run(opts options) error {
	return fmt.Errorf("capture not implemented yet for %q", opts.Key)
}
