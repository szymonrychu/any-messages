package config

import (
	"path/filepath"

	"github.com/szymonrychu/any-messages/internal/migrations"
)

// DatabaseFor is the store of one local tenant: with sqlite and a tenant, its own
// file <data_dir>/tenants/<tenant>.db (the store creates the directory);
// otherwise the configured database, which postgres shares across tenants.
func (c Config) DatabaseFor(tenant string) Database {
	if tenant == "" || c.Database.Driver != "sqlite" {
		return c.Database
	}
	return Database{Driver: "sqlite", URL: migrations.FileURI(filepath.Join(c.DataDir, "tenants", tenant+".db"))}
}
