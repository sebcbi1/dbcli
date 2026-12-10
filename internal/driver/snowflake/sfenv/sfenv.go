// Package sfenv sets gosnowflake's environment switches before gosnowflake initialises:
// it reads some of them in package variables, before any init function of the snowflake
// driver runs. Go initialises ready packages in import-path order, and this path sorts
// before github.com/snowflakedb/gosnowflake/v2, which does not import it. The skill CLI
// tests fail if a run writes into the home folder again.
package sfenv

import "os"

func init() {
	// On Linux gosnowflake makes ~/.cache/snowflake at start-up for its token cache, on
	// every dbcli run. An existing folder makes it create nothing (an unusable path would
	// print a warning before anything can silence its logger). No token lands there: dbcli
	// logs in with a password, which never uses the cache, and gosnowflake refuses a cache
	// folder whose mode is not 0700, which a shared /tmp is not.
	setDefault("SF_TEMPORARY_CREDENTIAL_CACHE_DIR", os.TempDir())
	// minicore is a native library gosnowflake writes to disk and loads with dlopen; dbcli
	// is built without cgo, so it cannot load, and nothing should be written to try.
	setDefault("SF_DISABLE_MINICORE", "true")
}

func setDefault(key, value string) {
	if os.Getenv(key) == "" {
		os.Setenv(key, value)
	}
}
