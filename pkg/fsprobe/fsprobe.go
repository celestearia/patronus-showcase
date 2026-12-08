// Measuring a storage location: is it there, can we write it, and is it on this machine?
//
// BUSINESS PURPOSE: the admin plane lets an operator point Patronus at directories to read documents from,
// at a place to write cleaned files, and at where the corpus lives — and any of those may be a mounted
// network share. A surface that lets you choose a location without telling you what you chose is how a
// corpus ends up on a NAS and nobody can explain why startup takes a minute.
//
// IT MEASURES RATHER THAN ASKS. Whether a path is remote is a property of the filesystem, not something an
// operator should have to declare and keep accurate: darwin answers it directly through MNT_LOCAL, and Linux
// through the filesystem magic number. The latency is a real timed round trip, not a guess from the type —
// a fast NAS on a wired LAN and a congested VPN mount are both "nfs" and are not the same thing to use.
//
// WHAT IT CANNOT DO, stated because the admin surface must not imply otherwise: Patronus reads and writes
// through the filesystem. "Somewhere else" means a path the operating system has mounted — NFS, SMB, AFP, a
// sshfs mount. There is no object-storage client here, and the corpus could not use one anyway: it is a
// SQLite file, which needs real file locking.
//
// CRITICALITY: MED — it informs a choice; it does not gate one.
// DEPENDENCIES: golang.org/x/sys/unix for statfs, behind build tags.
package fsprobe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Result is everything measured about one location.
type Result struct {
	Path     string // as configured
	Resolved string // absolute, as measured

	Exists   bool
	IsDir    bool
	Writable bool

	// FSType is the filesystem's own name ("apfs", "nfs", "smbfs"), or "" when it could not be read.
	FSType string
	// Remote reports that the filesystem is not local to this machine. MEASURED — see the build-tagged
	// files beside this one — rather than inferred from the path looking like a mount point.
	Remote bool
	// RemoteKnown is false when this platform cannot tell. A surface must then say it does not know rather
	// than render "local", which is the answer an operator would act on.
	RemoteKnown bool

	// Latency is a measured round trip to the location, not a property of its type: a wired NAS and a VPN
	// mount are both remote and are not the same thing to put a corpus on.
	Latency time.Duration

	Reason string // closed vocabulary: ok | missing | not_a_directory | unreadable | not_writable
	Detail string
}

// OK reports a location that exists, is a directory, and can be written.
func (r Result) OK() bool { return r.Reason == "ok" }

// Measure inspects one location. It never returns an error: every failure is a Reason an operator can read.
func Measure(path string) Result {
	result := Result{Path: path}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		result.Reason, result.Detail = "missing", "no path given"
		return result
	}
	resolved, err := filepath.Abs(trimmed)
	if err != nil {
		result.Reason, result.Detail = "unreadable", fmt.Sprintf("cannot resolve %q: %v", trimmed, err)
		return result
	}
	result.Resolved = resolved

	start := time.Now()
	info, err := os.Stat(resolved)
	result.Latency = time.Since(start)

	switch {
	case os.IsNotExist(err):
		result.Reason = "missing"
		result.Detail = "nothing at this path — a mount that is not mounted looks like this too"
		// The filesystem of the nearest existing ancestor still tells us where this WOULD live, which is
		// what an operator typing a new path wants to know before they create it.
		result.fillFilesystem(nearestExisting(resolved))
		return result
	case err != nil:
		result.Reason, result.Detail = "unreadable", fmt.Sprintf("cannot stat: %v", err)
		return result
	}
	result.Exists = true
	result.IsDir = info.IsDir()
	result.fillFilesystem(resolved)

	if !result.IsDir {
		result.Reason = "not_a_directory"
		result.Detail = fmt.Sprintf("exists but is not a directory (mode %s)", info.Mode())
		return result
	}
	// Writability is PROBED, not inferred from the mode bits: a read-only mount, an ACL, or a full disk all
	// present as a writable mode and fail at the moment it matters.
	if err := probeWritable(resolved); err != nil {
		result.Reason = "not_writable"
		result.Detail = fmt.Sprintf("cannot write here: %v", err)
		return result
	}
	result.Writable = true
	result.Reason = "ok"
	result.Detail = result.describe()
	return result
}

// MeasureFile measures a location that is a FILE rather than a directory — the gateway's own database, a
// corpus snapshot.
//
// It exists because Measure requires a directory and reported the gateway database as "not_a_directory",
// which is true and useless: the operator wants to know where that file lives, on what filesystem, and
// whether the gateway can still write it. So the file's own existence is reported, and writability is
// probed on its DIRECTORY — which is what actually governs whether the file can be created or replaced.
func MeasureFile(path string) Result {
	result := Result{Path: path}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		result.Reason, result.Detail = "missing", "no path given"
		return result
	}
	resolved, err := filepath.Abs(trimmed)
	if err != nil {
		result.Reason, result.Detail = "unreadable", fmt.Sprintf("cannot resolve %q: %v", trimmed, err)
		return result
	}
	result.Resolved = resolved

	start := time.Now()
	info, statErr := os.Stat(resolved)
	result.Latency = time.Since(start)
	result.fillFilesystem(nearestExisting(resolved))

	switch {
	case statErr == nil && info.IsDir():
		result.Reason = "not_a_file"
		result.Detail = "a directory is here, but this location is a file"
		result.Exists = true
		result.IsDir = true
		return result
	case statErr == nil:
		result.Exists = true
	case !os.IsNotExist(statErr):
		result.Reason, result.Detail = "unreadable", fmt.Sprintf("cannot stat: %v", statErr)
		return result
	}

	// Writability belongs to the containing directory: that is what decides whether the file can be created,
	// replaced, or journalled beside (SQLite writes -wal and -shm next to it).
	if err := probeWritable(filepath.Dir(resolved)); err != nil {
		result.Reason = "not_writable"
		result.Detail = fmt.Sprintf("its directory cannot be written: %v", err)
		return result
	}
	result.Writable = true
	result.Reason = "ok"
	if result.Exists {
		result.Detail = fmt.Sprintf("%s · %s", HumanBytes(info.Size()), result.describe())
	} else {
		result.Detail = "not created yet · " + result.describe()
	}
	return result
}

// HumanBytes renders a size an operator reads rather than counts. Exported because pkg/api's upload limits
// have to be stated in the same words as the sizes measured here — two formatters is how "64 MB" and
// "64.0 MB" end up on one page describing the same number.
func HumanBytes(size int64) string {
	switch {
	case size >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(size)/float64(int64(1)<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/float64(int64(1)<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f kB", float64(size)/float64(int64(1)<<10))
	}
	return fmt.Sprintf("%d bytes", size)
}

// MeasureReadOnly is Measure without the write probe, for locations Patronus only reads. Writing a probe
// file into someone's document share would be rude, and failing them for a read-only mount would be wrong.
func MeasureReadOnly(path string) Result {
	result := Measure(path)
	if result.Reason == "not_writable" {
		result.Reason = "ok"
		result.Detail = result.describe() + " · read-only"
	}
	return result
}

func (r *Result) fillFilesystem(path string) {
	if path == "" {
		return
	}
	fsType, remote, known := filesystemOf(path)
	r.FSType, r.Remote, r.RemoteKnown = fsType, remote, known
}

func (r Result) describe() string {
	where := "on this machine"
	switch {
	case !r.RemoteKnown:
		where = "on an unidentified filesystem"
	case r.Remote:
		where = "on a network filesystem"
	}
	if r.FSType != "" {
		where += " (" + r.FSType + ")"
	}
	return fmt.Sprintf("%s · %s round trip", where, r.Latency.Round(time.Microsecond))
}

// nearestExisting walks up until something exists, so a path that has not been created yet still reports
// which filesystem it would land on.
func nearestExisting(path string) string {
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
}

// probeWritable creates and removes a uniquely-named file. The name carries the pid so two gateways probing
// the same share cannot collide and report each other's probe as a failure.
func probeWritable(dir string) error {
	name := filepath.Join(dir, fmt.Sprintf(".patronus-write-probe-%d", os.Getpid()))
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	closeErr := file.Close()
	if err := os.Remove(name); err != nil {
		return err
	}
	return closeErr
}
