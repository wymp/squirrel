// Package version holds squirrel's build version, set at link time.
package version

// Version is overridden with -ldflags "-X github.com/wymp/squirrel/internal/version.Version=...".
var Version = "dev"
