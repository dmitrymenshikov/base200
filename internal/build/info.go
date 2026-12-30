// Package build holds version information injected at link time.
package build

// These variables are overridden with -ldflags "-X ...".
var (
	Version = "0.6.2"
	Commit  = "unknown"
	Date    = "unknown"
)

func Full() string {
	return Version + " (commit " + Commit + ", built " + Date + ")"
}
