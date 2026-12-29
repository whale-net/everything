// Command firmwareimport asks one LeafLab environment to import an App
// Registry firmware build. The release workflow runs it after `firmware record`.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
)

// Environment variables naming the LeafLab endpoint and the release CI client.
const (
	envAPIAddress   = "LEAFLAB_API_ADDRESS"
	envTokenURL     = "GRPC_AUTH_TOKEN_URL"
	envClientID     = "GRPC_AUTH_CLIENT_ID"
	envClientSecret = "GRPC_AUTH_CLIENT_SECRET"
)

func run(args []string) error {
	fs := flag.NewFlagSet("firmwareimport", flag.ContinueOnError)
	build := fs.Int64("build-number", 0, "App Registry build number to import")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *build <= 0 {
		return errors.New("--build-number must be positive")
	}
	return fmt.Errorf("import of build %d is not implemented", *build)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "firmwareimport:", err)
		os.Exit(1)
	}
}
