package storagehealth

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

const supportsStatfs = true

// platformStatfs reads the free space the caller may use and the volume's
// size. When the volume's flags cannot be read, ReadOnly stays false and the
// probe decides.
func platformStatfs(path string) (Volume, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return Volume{}, &fs.PathError{Op: "statfs", Path: path, Err: err}
	}
	var freeToCaller, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeToCaller, &total, &totalFree); err != nil {
		return Volume{}, &fs.PathError{Op: "statfs", Path: path, Err: err}
	}
	v := Volume{Free: freeToCaller, Total: total}
	root := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &root[0], uint32(len(root))); err == nil {
		var flags uint32
		if err := windows.GetVolumeInformation(&root[0], nil, 0, nil, nil, &flags, nil, 0); err == nil &&
			flags&windows.FILE_READ_ONLY_VOLUME != 0 {
			v.ReadOnly = true
		}
	}
	return v, nil
}
