package storagehealth

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

const supportsStatfs = true

func platformStatfs(path string) (Volume, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Volume{}, &fs.PathError{Op: "statfs", Path: path, Err: err}
	}
	return Volume{
		ReadOnly: st.Flags&unix.MNT_RDONLY != 0,
		Free:     st.Bavail * uint64(st.Bsize),
		Total:    st.Blocks * uint64(st.Bsize),
	}, nil
}
