// Package env provides environment variable handling utilities for mage-x,
// including loading from .env files and type-safe value retrieval.
//
// # Loading Environment Files
//
// Load environment variables from .env files at startup:
//
//	if err := env.LoadStartupEnv(); err != nil {
//	    log.Printf("Could not load env files: %v", err)
//	}
//
// # Retrieving Values
//
// Type-safe accessors for environment variables:
//
//	debug := env.GetBool("DEBUG", false)
//	port := env.GetInt("PORT", 8080)
//	timeout := env.GetDuration("TIMEOUT", 30*time.Second)
//	tags := env.GetString("BUILD_TAGS", "")
//
// # Environment Variables
//
// Common mage-x environment variables:
//
//   - MAGE_X_BUILD_TAGS: Build tags to pass to go build
//   - MAGE_X_CACHE_DISABLED: Disable build caching
//   - MAGE_X_REQUIRE_CHECKSUMS: Require checksums for script downloads
//   - DEBUG: Enable debug mode (disables binary stripping)
//   - VERBOSE: Enable verbose output
//
// # .env File Format
//
// The .env file format supports:
//
//	KEY=value                      # inline comment after whitespace
//	export KEY=value
//	EXPANDED=${HOME}/bin           # unquoted and double-quoted values expand
//	QUOTED="value with ${USER}"
//	LITERAL='run ${DATABASE_URL}'  # single-quoted values are kept literally
//	# Comments are ignored
//
// LoadStartupEnv loads the current directory and up to three parent directories,
// farthest first, so the nearest directory's value wins. Within a directory it
// loads .github/env/*.env in lexicographic order or, without them, the legacy
// files .github/.env.base, .env.base, .github/.env.custom, .env.custom,
// .env.local, and .env; a later file overrides an earlier one.
//
// Variables listed in MAGE_X_ENV_PRESERVE (see EnvPreserve) that are set when
// the process first loads env files are never replaced by any file, and
// LoadedFrom reports which file set a variable.
package env
