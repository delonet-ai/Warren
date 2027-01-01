package recovery

import (
	"os"
	"syscall"
)

// No shell, credentials file, mount helper or password in argv. Share.Valid rejects
// option separators. Mount only for the lifetime of the job.
func mount(s Share, fn func(string) error) (err error) {
	root, e := os.MkdirTemp("/tmp", ".warren-nas-")
	if e != nil {
		return ErrShare
	}
	defer os.Remove(root)
	unc := "//" + s.Host + "/" + s.Folder
	opts := "vers=3.0,ip=" + s.Host + ",username=" + s.User + ",pass=" + s.Password + ",file_mode=0600,dir_mode=0700,cache=none,soft,noserverino"
	if len(opts) >= 4096 || syscall.Mount(unc, root, "cifs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, opts) != nil {
		return ErrShare
	}
	defer func() {
		if syscall.Unmount(root, syscall.MNT_DETACH) != nil {
			err = ErrShare
		}
	}()
	return fn(root)
}
