//go:build !unix

package sqlite

// diskAvailable is not implemented on this platform; the scrub then runs and relies
// on VACUUM failing cleanly (and being retried on the next start) if space runs out.
func diskAvailable(dir string) (uint64, bool) {
	return 0, false
}
