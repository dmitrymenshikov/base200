// Package paths holds the on-disk layout that more than one binary has to
// agree on. Keeping it in a dependency-free package lets the panel (which
// renders nginx configs) and the root helper (which runs certbot) share one
// definition instead of hardcoding the same directory twice.
package paths

// AcmeWebroot is the HTTP-01 challenge webroot: certbot writes into it as
// root, nginx serves the files as www-data.
//
// It must stay outside /var/lib/base200, which is 0750 base200:base200: the
// nginx worker cannot traverse that directory, so every challenge served from
// there is answered with 403 and no certificate can be issued.
const AcmeWebroot = "/var/www/base200-acme"
