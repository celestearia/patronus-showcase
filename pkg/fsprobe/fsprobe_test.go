// Brutal table over the storage-location probe, written as "assume it is wrong".
//
// The high-value cases are the ones where a wrong answer is ACTED on: a location reported writable that is
// not, a path reported local that is on a share, and a platform that cannot tell reporting "local" anyway.
// The last is the subtle one — an unmeasured answer rendered as a measurement.
package fsprobe

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMeasure_AHealthyDirectory(t *testing.T) {
	dir := t.TempDir()
	got := Measure(dir)
	if !got.OK() {
		t.Fatalf("a writable temp dir measured as %q: %s", got.Reason, got.Detail)
	}
	if !got.Exists || !got.IsDir || !got.Writable {
		t.Errorf("flags wrong: %+v", got)
	}
	if got.Resolved == "" || !filepath.IsAbs(got.Resolved) {
		t.Errorf("Resolved = %q, want an absolute path", got.Resolved)
	}
	if got.Latency <= 0 {
		t.Error("latency was not measured")
	}
	if got.Detail == "" {
		t.Error("a healthy location still needs a description — it is where the operator reads the filesystem")
	}
	// On the platforms we ship, the filesystem must be identified. A temp dir is local by construction.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if !got.RemoteKnown {
			t.Errorf("the filesystem was not identified on %s: %+v", runtime.GOOS, got)
		}
		if got.Remote {
			t.Errorf("a temp dir measured as remote: fstype=%q", got.FSType)
		}
		if got.FSType == "" {
			t.Error("the filesystem type was not read")
		}
	}
}

func TestMeasure_EveryFailureIsNamed(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path, want string
	}{
		{"nothing there", filepath.Join(dir, "absent"), "missing"},
		{"a file where a directory is wanted", file, "not_a_directory"},
		{"no path at all", "", "missing"},
		{"whitespace only", "   ", "missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Measure(tc.path)
			if got.Reason != tc.want {
				t.Fatalf("Measure(%q) = %q, want %q", tc.path, got.Reason, tc.want)
			}
			if got.Detail == "" {
				t.Error("a failure needs prose — the reason token alone is not actionable")
			}
			if got.OK() {
				t.Error("a failed measurement reported OK")
			}
		})
	}
}

// TestMeasure_WritabilityIsProbedNotInferred. A read-only mount, an ACL, or a full disk all present as a
// writable mode and fail at the moment it matters.
func TestMeasure_WritabilityIsProbedNotInferred(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root, which can write a mode-0500 directory")
	}
	dir := filepath.Join(t.TempDir(), "readonly")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	got := Measure(dir)
	if got.Writable {
		t.Fatalf("a mode-0500 directory measured as writable: %+v", got)
	}
	if got.Reason != "not_writable" {
		t.Errorf("reason = %q, want not_writable", got.Reason)
	}
	// It exists and IS a directory — those facts must survive the write failure, or the surface reports a
	// missing location when the truth is a permissions problem.
	if !got.Exists || !got.IsDir {
		t.Errorf("the write failure lost the earlier facts: %+v", got)
	}

	// A location Patronus only READS from must not be failed for being read-only.
	readOnly := MeasureReadOnly(dir)
	if !readOnly.OK() {
		t.Errorf("MeasureReadOnly failed a read-only directory: %q %s", readOnly.Reason, readOnly.Detail)
	}
	if !strings.Contains(readOnly.Detail, "read-only") {
		t.Errorf("MeasureReadOnly does not say the location is read-only: %q", readOnly.Detail)
	}
}

// TestMeasure_WriteProbeLeavesNothingBehind: probing someone's document share must not litter it.
func TestMeasure_WriteProbeLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	before, _ := os.ReadDir(dir)
	for range 3 {
		if got := Measure(dir); !got.OK() {
			t.Fatalf("probe failed: %s", got.Detail)
		}
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		names := make([]string, 0, len(after))
		for _, entry := range after {
			names = append(names, entry.Name())
		}
		t.Fatalf("the write probe left files behind: %v", names)
	}
}

// TestMeasure_AMissingPathStillReportsItsFilesystem. Someone typing a path that does not exist yet most
// wants to know where it WOULD live — that is the whole question when choosing storage.
func TestMeasure_AMissingPathStillReportsItsFilesystem(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("filesystem identification is platform-specific")
	}
	got := Measure(filepath.Join(t.TempDir(), "deep", "not", "created", "yet"))
	if got.Reason != "missing" {
		t.Fatalf("reason = %q, want missing", got.Reason)
	}
	if !got.RemoteKnown || got.FSType == "" {
		t.Errorf("a missing path did not report the filesystem it would land on: %+v", got)
	}
	// And it must say WHY missing is ambiguous — an unmounted share looks exactly like this.
	if !strings.Contains(got.Detail, "mount") {
		t.Errorf("detail %q does not mention that an unmounted share looks the same", got.Detail)
	}
}

// TestRemoteIsNeverGuessed is the honesty case. A platform that cannot identify the filesystem must report
// "not known", because an operator told "local" about a share would put a corpus on it.
func TestRemoteIsNeverGuessed(t *testing.T) {
	fsType, remote, known := filesystemOf(t.TempDir())
	switch runtime.GOOS {
	case "darwin", "linux":
		if !known {
			t.Fatalf("%s must identify a local temp dir, got type=%q", runtime.GOOS, fsType)
		}
		if remote {
			t.Errorf("a temp dir identified as remote (%q)", fsType)
		}
	default:
		if known {
			t.Error("an unsupported platform claimed to know the filesystem")
		}
	}
	// An unreadable path must not come back as a confident "local".
	if _, remote, known := filesystemOf("/this/does/not/exist/anywhere"); known || remote {
		t.Errorf("an unstattable path reported known=%v remote=%v, want both false", known, remote)
	}
	// And the Result must carry that uncertainty into its prose rather than printing "on this machine".
	unknown := Result{RemoteKnown: false, FSType: ""}
	if strings.Contains(unknown.describe(), "on this machine") {
		t.Errorf("an unidentified filesystem describes itself as local: %q", unknown.describe())
	}
	if !strings.Contains(unknown.describe(), "unidentified") {
		t.Errorf("an unidentified filesystem does not say so: %q", unknown.describe())
	}
	// A remote one must say network, not machine.
	networked := Result{RemoteKnown: true, Remote: true, FSType: "nfs"}
	if !strings.Contains(networked.describe(), "network") || strings.Contains(networked.describe(), "on this machine") {
		t.Errorf("a network filesystem describes itself as %q", networked.describe())
	}
}

// TestMeasureFile_ForLocationsThatAreFiles. Measuring the gateway's own database as a directory reported
// "not_a_directory" — true, and useless: the operator wants to know where that file lives, on what
// filesystem, and whether it can still be written. Found by running the real endpoint and reading its output.
func TestMeasureFile_ForLocationsThatAreFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "gateway.sqlite3")
	if err := os.WriteFile(file, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}

	got := MeasureFile(file)
	if !got.OK() {
		t.Fatalf("an existing, writable database measured as %q: %s", got.Reason, got.Detail)
	}
	if !got.Exists || got.IsDir {
		t.Errorf("flags wrong for a file: %+v", got)
	}
	// The size is what an operator actually wants from a database location.
	if !strings.Contains(got.Detail, "kB") && !strings.Contains(got.Detail, "bytes") {
		t.Errorf("detail %q does not report the file's size", got.Detail)
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if !got.RemoteKnown || got.FSType == "" {
			t.Errorf("the filesystem was not identified: %+v", got)
		}
	}

	// A file that does not exist yet is fine — the gateway creates it on first boot — but it must say so.
	absent := MeasureFile(filepath.Join(dir, "not-created.sqlite3"))
	if !absent.OK() {
		t.Fatalf("a not-yet-created database measured as %q: %s", absent.Reason, absent.Detail)
	}
	if !strings.Contains(absent.Detail, "not created yet") {
		t.Errorf("detail %q does not say the file does not exist yet", absent.Detail)
	}

	// A directory where a file is expected is the inverse mistake, and must be named as such.
	if got := MeasureFile(dir); got.Reason != "not_a_file" {
		t.Errorf("MeasureFile(a directory) = %q, want not_a_file", got.Reason)
	}
}

// TestMeasureFile_WritabilityIsTheDIRECTORYS. SQLite writes -wal and -shm beside the database, so what
// governs whether it can be written is the containing directory, not the file's own mode.
func TestMeasureFile_WritabilityIsTheDirectorys(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	got := MeasureFile(filepath.Join(dir, "gateway.sqlite3"))
	if got.Writable {
		t.Fatalf("a database in a read-only directory measured as writable: %+v", got)
	}
	if got.Reason != "not_writable" {
		t.Errorf("reason = %q, want not_writable", got.Reason)
	}
	if !strings.Contains(got.Detail, "directory") {
		t.Errorf("detail %q does not say it is the DIRECTORY that cannot be written", got.Detail)
	}
}

func TestHumanBytes(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want string
	}{
		{0, "0 bytes"}, {512, "512 bytes"}, {2048, "2.0 kB"},
		{43_159_552, "41.2 MB"}, // the real corpus, as the admin surface already reports it
		{3 << 30, "3.0 GB"},
	} {
		if got := HumanBytes(tc.size); got != tc.want {
			t.Errorf("HumanBytes(%d) = %q, want %q", tc.size, got, tc.want)
		}
	}
}
