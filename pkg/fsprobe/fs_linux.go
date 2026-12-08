//go:build linux

// Filesystem identification on Linux.
//
// Linux has no MNT_LOCAL, so this matches the superblock magic number — the stable, kernel-defined identity
// of a filesystem type. Matching magic numbers rather than a mount-table string means a bind mount or an
// unusual mount point cannot disguise what the filesystem actually is.
//
// An UNRECOGNISED magic is reported as "not known", never as local: an operator told "local" about a mount
// this build has not heard of would act on an answer nobody checked.
package fsprobe

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// networkFilesystems are the magic numbers of filesystems that are not on this machine.
var networkFilesystems = map[int64]string{
	0x6969:     "nfs",
	0xFF534D42: "cifs",
	0xFE534D42: "smb2",
	0x517B:     "smbfs",
	0x73757245: "coda",
	0x00C36400: "ceph",
	0x01021997: "v9fs",
	0xBACBACBC: "vmhgfs",
	0x65735546: "fuse", // sshfs, rclone, davfs and friends all surface as fuse
}

// localFilesystems are the ones known to be on this machine, so an unknown magic can be reported as unknown
// rather than guessed in either direction.
var localFilesystems = map[int64]string{
	0xEF53:     "ext",
	0x58465342: "xfs",
	0x9123683E: "btrfs",
	0x01021994: "tmpfs",
	0x6969696C: "overlay",
	0x4D44:     "vfat",
	0x52654973: "reiserfs",
	0x3153464A: "jfs",
	0x2FC12FC1: "zfs",
}

func filesystemOf(path string) (fsType string, remote, known bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", false, false
	}
	magic := int64(st.Type)
	if name, ok := networkFilesystems[magic]; ok {
		return name, true, true
	}
	if name, ok := localFilesystems[magic]; ok {
		return name, false, true
	}
	return fmt.Sprintf("0x%x", magic), false, false
}
