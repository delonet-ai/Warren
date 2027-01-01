package recovery

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

const MaxBundle = 256 << 20
const manifestName = "WARREN-TRANSFER-1"
const maxIndex = 1 << 20

type member struct {
	Name string
	Size int64
	Sum  [32]byte
}

func packMember(name string) bool {
	return ValidName(name, "router") || ValidName(name, "infra") || ValidName(name, "rights") || ValidName(name, "asset")
}
func (v Vault) copyMember(name string, w io.Writer) (member, error) {
	var m member
	path := filepath.Join(v.Dir, name)
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > MaxSize+(2<<20) {
		return m, ErrArchive
	}
	f, e := os.Open(path)
	if e != nil {
		return m, e
	}
	defer f.Close()
	got, e := f.Stat()
	if e != nil || !os.SameFile(got, st) {
		return m, ErrArchive
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(w, h), io.LimitReader(f, st.Size()+1))
	if e != nil || n != st.Size() {
		return m, ErrArchive
	}
	m.Name, m.Size = name, n
	copy(m.Sum[:], h.Sum(nil))
	return m, nil
}

// A single authenticated index covers the order, lengths and hashes, including
// rights records that were added AFTER the selected router snapshot.
func (v Vault) Pack(w io.Writer, names []string) error {
	if len(names) == 0 || len(names) > 4096 || !ValidName(names[0], "router") {
		return ErrArchive
	}
	seen := map[string]bool{}
	var index []member
	var total int64
	for _, name := range names {
		if seen[name] || !packMember(name) {
			return ErrArchive
		}
		seen[name] = true
		m, e := v.copyMember(name, io.Discard)
		if e != nil {
			return e
		}
		total += m.Size
		index = append(index, m)
	}
	raw, e := json.Marshal(index)
	if e != nil || len(raw) > maxIndex {
		return ErrArchive
	}
	head, e := v.seal(manifestName, raw)
	if e != nil || len(head) > maxIndex || total+4+int64(len(head)) > MaxBundle {
		return ErrArchive
	}
	if e = binary.Write(w, binary.BigEndian, uint32(len(head))); e != nil {
		return e
	}
	if _, e = w.Write(head); e != nil {
		return e
	}
	for _, m := range index {
		if got, e := v.copyMember(m.Name, w); e != nil || got != m {
			return ErrArchive
		}
	}
	return nil
}

// Dir is a new private staging directory. The caller owns cleanup and atomic
// publication after all regular snapshot checks have passed.
func (v Vault) Unpack(r io.Reader) (string, error) {
	var n uint32
	if binary.Read(r, binary.BigEndian, &n) != nil || n == 0 || n > maxIndex {
		return "", ErrArchive
	}
	head := make([]byte, n)
	if _, e := io.ReadFull(r, head); e != nil {
		return "", ErrArchive
	}
	raw, e := v.open(manifestName, head)
	var index []member
	if e != nil || len(raw) > maxIndex || json.Unmarshal(raw, &index) != nil || len(index) == 0 || len(index) > 4096 || !ValidName(index[0].Name, "router") {
		return "", ErrArchive
	}
	total := int64(n) + 4
	for i, m := range index {
		if !packMember(m.Name) || i != 0 && ValidName(m.Name, "router") || m.Size <= 0 || m.Size > MaxSize+(2<<20) {
			return "", ErrArchive
		}
		total += m.Size
		if total > MaxBundle {
			return "", ErrArchive
		}
		f, e := os.OpenFile(filepath.Join(v.Dir, m.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return "", ErrShare
		}
		h := sha256.New()
		_, e = io.CopyN(io.MultiWriter(f, h), r, m.Size)
		if e == nil {
			e = f.Sync()
		}
		if f.Close() != nil || e != nil || [32]byte(h.Sum(nil)) != m.Sum {
			return "", ErrArchive
		}
	}
	if _, e = io.ReadFull(r, make([]byte, 1)); e != io.EOF {
		return "", ErrArchive
	}
	return index[0].Name, nil
}
