package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
	"warren/core/lab"
	"warren/core/recovery"
)

const transferDir = "/tmp/warren-transfer"
const incoming = transferDir + "/incoming"
const outgoing = transferDir + "/outgoing"

var errBundle = errors.New("проверьте файл .wrb, ключ, свободное место и совместимость профиля")

func ensureTransfer() bool {
	if e := os.Mkdir(transferDir, 0700); e != nil && !os.IsExist(e) {
		return false
	}
	return private(transferDir, true)
}
func cleanupTransfer() {
	if !private(transferDir, true) {
		return
	}
	for _, path := range []string{incoming, outgoing} {
		if st, e := os.Lstat(path); e == nil && st.Mode().IsRegular() && time.Since(st.ModTime()) > 30*time.Minute {
			_ = os.Remove(path)
		}
	}
}
func validBundleHash(hash string) bool {
	_, e := hex.DecodeString(hash)
	return len(hash) == 64 && e == nil
}

func exportBundle(v recovery.Vault, name string) (string, error) {
	if !ensureTransfer() {
		return "", errStore
	}
	r, n, _, e := readSnapshot(v, name)
	if e != nil {
		return "", e
	}
	if lab.VerifyProfile(r.Profile) != nil {
		return "", errCopy
	}
	if _, e = revokedIDs(v); e != nil {
		return "", e
	}
	names := []string{name}
	if r.Infra != "" {
		names = append(names, r.Infra, n.Asset)
	}
	rights, e := v.List("rights")
	if e != nil {
		return "", e
	}
	f, e := os.CreateTemp(transferDir, ".download-")
	if e != nil {
		return "", errStore
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	e = v.Pack(io.MultiWriter(f, h), append(names, rights...))
	if f.Close() != nil || e != nil || os.Rename(f.Name(), outgoing) != nil {
		return "", errBundle
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func importBundle(key, hash string) (string, error) {
	if !ensureTransfer() {
		return "", errStore
	}
	if _, e := os.Lstat(lab.PersistentRoot); !os.IsNotExist(e) {
		return "", errInUse
	}
	st, e := os.Lstat(incoming)
	if e != nil || !st.Mode().IsRegular() || st.Size() > recovery.MaxBundle {
		return "", errBundle
	}
	in, e := os.Open(incoming)
	if e != nil {
		return "", errBundle
	}
	defer in.Close()
	if got, e := in.Stat(); e != nil || !os.SameFile(st, got) {
		return "", errBundle
	}
	tmp, e := os.MkdirTemp(filepath.Dir(recovery.LocalDir), ".import-")
	if e != nil {
		return "", errStore
	}
	defer os.RemoveAll(tmp)
	v := recovery.Vault{Dir: tmp, Key: key}
	h := sha256.New()
	name, e := v.Unpack(io.TeeReader(io.LimitReader(in, recovery.MaxBundle+1), h))
	if e != nil || hex.EncodeToString(h.Sum(nil)) != hash {
		return "", errBundle
	}
	if _, e = revokedIDs(v); e != nil {
		return "", e
	}
	if e = restoreBackup(v, name, false); e != nil {
		return "", e
	}
	raw, e := v.Read("router", name)
	var image RouterImage
	if e != nil || json.Unmarshal(raw, &image) != nil {
		return "", errCopy
	}
	if _, e = lab.RestoreProfile(image.Profile, false); e != nil {
		return "", errCopy
	}
	if e = publishImport(tmp, recovery.LocalDir); e != nil {
		return "", e
	}
	if current, e := os.Lstat(incoming); e == nil && os.SameFile(st, current) {
		_ = os.Remove(incoming)
	}
	return name, nil
}

func publishImport(src, dest string) error {
	if _, e := os.Lstat(dest); !os.IsNotExist(e) {
		if !private(dest, true) {
			return errInUse
		}
		files, e := os.ReadDir(dest)
		if e != nil || len(files) != 0 {
			return errInUse
		}
		if os.Remove(dest) != nil {
			return errInUse
		}
	}
	d, e := os.Open(src)
	if e != nil {
		return errStore
	}
	defer d.Close()
	parent, e := os.Open(filepath.Dir(dest))
	if e != nil {
		return errStore
	}
	defer parent.Close()
	if d.Sync() != nil || os.Rename(src, dest) != nil || parent.Sync() != nil {
		return errStore
	}
	return nil
}
