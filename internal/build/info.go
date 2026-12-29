// Package build holds version information injected at link time.
package build

// These variables are overridden with -ldflags "-X ...".
var (
	Version = "0.4.11"
	Commit  = "unknown"
	Date    = "unknown"
)

func Full() string {
	return Version + " (commit " + Commit + ", built " + Date + ")"
}
