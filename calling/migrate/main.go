// Command migrate applies calling's schema (calling/migrate/schema/migrations)
// through libs/go/migrate's standard CLI. Runs as a Helm job ahead of the
// server.
package main

import (
	"github.com/whale-net/everything/calling/migrate/schema"
	"github.com/whale-net/everything/libs/go/migrate"
)

func main() {
	migrate.RunCLI(schema.Migrations, schema.Dir)
}
