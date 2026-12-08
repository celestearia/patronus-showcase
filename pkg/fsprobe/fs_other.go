//go:build !darwin && !linux

// Filesystem identification is unavailable on this platform, so it says so. Reporting "local" here would be
// an answer nobody measured, and the surface renders "not known" differently on purpose.
package fsprobe

func filesystemOf(string) (fsType string, remote, known bool) { return "", false, false }
