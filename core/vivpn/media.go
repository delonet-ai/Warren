package vivpn

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const media = "/etc/warren/vivpn-media"

// Private media is assembled separately. No Cisco executable enters the public bundle.
var pins = map[string]string{
	"cisco-ui":                  "4267161bf1af56f17ae3265fd6fd4f9ea389b1d7633b369b03a3c4dfb38b20d7",
	"lxc.conf":                  "debf30a2c682ea0d6f4aff6e9d9b2e9cd27f17a84f52546045fd295f6643a764",
	"posture.deb":               "8af917664bf3de02fc425d2fdd72b922b61c195f20edd06e191488df7789f0d3",
	"ubuntu.tgz":                "7b2dced6dd56ad5e4a813fa25c8de307b655fdabc6ea9213175a92c48dabb048",
	"vpn.deb":                   "d2756ba441371780a1a5793f4430ad0069c494ce9de5e17ba3eff01b9e2fcbc6",
	"warren-vivpn-cisco.init":   "b9de75d60e7ed080d6d9c28555732fa17e2e25f7ee4a2ba8f8b939732be4164e",
	"warren-vivpn-network":      "6f15f8c50913cb83bbdf3cf0a4ef7bd902f754a9ebfe1352d58ce963899c8764",
	"warren-vivpn-network.init": "22e610e5348c23e143919e4d5a7a35e13cfe8af50b57f60e4eda338b28b438e3",
	"warren-vivpn-prepare":      "9d8da3d0c08d4ac29a31f846ff6f55ffed31c8d68dfc0955f8ec086b89bdc138",
	"warren-vivpn-rootfs":       "9e3784175673b1c6350dfbf49932418e4869b0cebfdbe06e1385ba7822236c07",
}

func Media() bool {
	st, e := os.Lstat(media)
	return e == nil && st.IsDir() && st.Mode().Perm() == 0700 && st.Sys().(*syscall.Stat_t).Uid == 0
}
func verifyMedia(dir string) error {
	for name, want := range pins {
		file := filepath.Join(dir, name)
		s, e := os.Lstat(file)
		if e != nil || !s.Mode().IsRegular() || s.Size() > 128<<20 || s.Mode().Perm()&0022 != 0 || int(s.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			return errUnavailable
		}
		f, e := os.Open(file)
		if e != nil {
			return e
		}
		sum := sha256.New()
		_, e = io.Copy(sum, f)
		f.Close()
		if e != nil || fmt.Sprintf("%x", sum.Sum(nil)) != want {
			return errUnavailable
		}
	}
	return nil
}
func Prepare() error {
	if !Owned() || !Media() || Backend() || verifyMedia(media) != nil {
		return errUnavailable
	}
	return locked(root, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", media+"/warren-vivpn-prepare")
		cmd.Env = []string{"HOME=/root", "LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
		return cmd.Run()
	})
}
