// Package migrations embeds Faro's SQL so the binary and the test harness
// apply exactly the same schema.
//
// Layout:
//
//	migrations/*.sql             goose migrations (applied by db.Migrate as app_migrator)
//	migrations/bootstrap/*.sql   cluster-level role bootstrap (applied by a superuser
//	                             or CREATEROLE admin, outside goose; see BootstrapRoles)
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed *.sql
var sqlFiles embed.FS

//go:embed bootstrap/roles.sql
var bootstrapRoles string

// FS holds the goose migrations (*.sql at the root of this directory only).
// The bootstrap/ subdirectory is deliberately not part of it.
var FS fs.FS = sqlFiles

// BootstrapRoles returns the idempotent, adaptive role bootstrap script
// (bootstrap/roles.sql). It runs as a superuser or non-superuser CREATEROLE
// admin before migrations.
func BootstrapRoles() string {
	return bootstrapRoles
}
