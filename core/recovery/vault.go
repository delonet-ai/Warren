// Package recovery writes authenticated, immutable snapshots to a private directory or NAS share.
// An index is never overwritten. A snapshot becomes visible only after readback.
package recovery

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

var ErrArchive = errors.New("неверный ключ, формат или содержимое копии")
var ErrShare = errors.New("не удалось записать и проверить копию в хранилище")

const MaxSize = 96 << 20
const magic = "WARREN-BACKUP-1\n"

var nameRE = regexp.MustCompile(`^(router|infra|asset|rights)-[0-9]{8}T[0-9]{6}Z-[a-f0-9]{16}\.wrn$`)

type Vault struct {
	Dir string
	Key string
}

func NewKey() string {
	var key [32]byte
	rand.Read(key[:])
	return base64.RawURLEncoding.EncodeToString(key[:])
}
func ValidKey(key string) bool {
	b, e := base64.RawURLEncoding.Strict().DecodeString(key)
	return e == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == key
}
func ValidName(s, kind string) bool {
	return nameRE.MatchString(s) && len(s) > len(kind) && s[:len(kind)+1] == kind+"-"
}
func (v Vault) cipher() (cipher.AEAD, error) {
	if !ValidKey(v.Key) {
		return nil, ErrArchive
	}
	k, _ := base64.RawURLEncoding.DecodeString(v.Key)
	b, e := aes.NewCipher(k)
	if e != nil {
		return nil, ErrArchive
	}
	return cipher.NewGCMWithRandomNonce(b)
}
func (v Vault) seal(name string, raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxSize || (name != manifestName && !nameRE.MatchString(name)) {
		return nil, ErrArchive
	}
	a, e := v.cipher()
	if e != nil {
		return nil, e
	}
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if _, e = w.Write(raw); e != nil || w.Close() != nil {
		return nil, ErrArchive
	}
	return a.Seal([]byte(magic), nil, buf.Bytes(), []byte(magic+name)), nil
}
func (v Vault) open(name string, data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte(magic)) || (name != manifestName && !nameRE.MatchString(name)) {
		return nil, ErrArchive
	}
	a, e := v.cipher()
	if e != nil {
		return nil, e
	}
	plain, e := a.Open(nil, nil, data[len(magic):], []byte(magic+name))
	if e != nil {
		return nil, ErrArchive
	}
	z, e := gzip.NewReader(bytes.NewReader(plain))
	if e != nil {
		return nil, ErrArchive
	}
	raw, e := io.ReadAll(io.LimitReader(z, MaxSize+1))
	if e != nil || z.Close() != nil || len(raw) == 0 || len(raw) > MaxSize {
		return nil, ErrArchive
	}
	return raw, nil
}
func (v Vault) read(path, name string) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > MaxSize+(2<<20) {
		return nil, ErrArchive
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, ErrArchive
	}
	defer f.Close()
	got, e := f.Stat()
	if e != nil || !os.SameFile(st, got) {
		return nil, ErrArchive
	}
	data, e := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if e != nil || int64(len(data)) != st.Size() {
		return nil, ErrArchive
	}
	return v.open(name, data)
}
func (v Vault) Read(kind, name string) ([]byte, error) {
	if !ValidName(name, kind) {
		return nil, ErrArchive
	}
	return v.read(filepath.Join(v.Dir, name), name)
}
func (v Vault) List(kind string) ([]string, error) {
	files, e := os.ReadDir(v.Dir)
	if e != nil {
		return nil, ErrShare
	}
	var names []string
	for _, f := range files {
		if ValidName(f.Name(), kind) {
			names = append(names, f.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, nil
}
func (v Vault) Save(kind string, raw []byte) (string, error) {
	var nonce [8]byte
	rand.Read(nonce[:])
	name := kind + "-" + time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(nonce[:]) + ".wrn"
	data, e := v.seal(name, raw)
	if e != nil {
		return "", e
	}
	f, e := os.CreateTemp(v.Dir, ".pending-")
	if e != nil {
		return "", ErrShare
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	if f.Close() != nil || e != nil {
		return "", ErrShare
	}
	check, e := v.read(tmp, name)
	if e != nil || sha256.Sum256(check) != sha256.Sum256(raw) {
		return "", ErrShare
	}
	dest := filepath.Join(v.Dir, name)
	if _, e = os.Lstat(dest); !os.IsNotExist(e) || os.Rename(tmp, dest) != nil {
		return "", ErrShare
	}
	return name, nil
}
