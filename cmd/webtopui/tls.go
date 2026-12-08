package main

import "crypto/tls"

// insecureLocal is used only by -healthcheck, which probes 127.0.0.1 where the
// certificate (issued for the public host name) cannot match.
func insecureLocal() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true} //nolint:gosec // loopback health probe only
}
