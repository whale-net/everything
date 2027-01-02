// Package schema embeds calling's golang-migrate SQL migrations and exposes
// them as an embed.FS. The migration runner (calling/migrate) and the
// Postgres integration tests apply the same SQL from this one copy.
package schema

import "embed"

// Migrations is the embedded set of golang-migrate SQL files. "all:" keeps
// the embed valid while the migrations directory is still being filled.
//
//go:embed all:migrations
var Migrations embed.FS

// Dir is the subdirectory within Migrations holding the migration files,
// for use with libs/go/migrate.NewRunner / RunCLI.
const Dir = "migrations"
