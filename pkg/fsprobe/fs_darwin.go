//go:build darwin

// Filesystem identification on darwin.
//
// MNT_LOCAL is the authoritative answer and is why this does not match on type NAMES: the kernel already
// knows whether a mount is local, and a name list would have to be kept current with every filesystem
// anyone might mount. The name is still read, but only to SHOW the operator what it is.
package fsprobe

import "golang.org/x/sys/unix"

func filesystemOf(path string) (fsType string, remote, known bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", false, false
	}
	name := make([]byte, 0, len(st.Fstypename))
	for _, c := range st.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return string(name), st.Flags&unix.MNT_LOCAL == 0, true
}
