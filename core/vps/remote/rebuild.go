package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"warren/core/lab"
	"warren/core/recovery"
	"warren/core/routing"
)

const recoveryHelper = "7a6f2ed1e1dc579e7b2effbbe067f06e4fd4b6cb2dc900ff44663e65f4ef5c95"

// Exit ownership is an independent witness. Never re-create an absent or
// disabled exit from an old snapshot: it might have been revoked while offline.
func checkExit(old, next *hopController, apply bool) error {
	raw, e := pinned(old.e.home, "warren-recovery.py", recoveryHelper, 65536)
	if e != nil || digest(raw) != recoveryHelper {
		return errArtifact
	}
	op := "inspect"
	if apply {
		op = "rebind"
	}
	p := old.p
	header, _ := json.Marshal(obj{"op": op, "address": p.ExitIP, "id": p.ID, "owner": p.Owner,
		"before": p.config(false, p.ExitIP, p.ExitIP), "after": next.p.config(false, p.ExitIP, p.ExitIP)})
	result, e := old.e.exchange(raw, header, nil)
	var r struct{ OK bool }
	if e != nil || json.Unmarshal(result, &r) != nil || !r.OK {
		return errRevoked
	}
	return nil
}

func bindTarget(dir string, c BackupRequest) error {
	if routing.ValidateEgressIPs([]string{c.IP}) != nil || !strings.HasPrefix(c.Pin, "SHA256:") || len(c.Public) > 128 {
		return errTarget
	}
	h, e := controllers(dir)
	if e != nil {
		return e
	}
	if c.IP == h.m.dst.Address || c.IP == h.e.dst.Address || c.Pin == h.m.dst.Pin || c.Pin == h.e.dst.Pin {
		return errTarget
	}
	t := h.m.dst
	t.Address = c.IP
	t.Pin = c.Pin
	raw, _ := json.Marshal(t)
	if e = (&manager{home: h.m.home}).store("target.json", raw); e != nil {
		return e
	}
	hosts := []byte(c.IP + " ssh-ed25519 " + c.Public + "\n")
	if e = (&manager{home: filepath.Join(h.m.home, ".ssh")}).store("known_hosts", hosts); e != nil {
		return e
	}
	if e = h.m.load(); e != nil {
		return e
	}
	return nil
}

type movePair struct{ old, next *hopController }

func prepareMove(src, dst string, c BackupRequest, denied map[string]bool) ([]movePair, []lab.RestoredEntry, error) {
	old, e := controllers(src)
	if e != nil {
		return nil, nil, e
	}
	if e = bindTarget(dst, c); e != nil {
		return nil, nil, e
	}
	next, e := controllers(dst)
	if e != nil {
		return nil, nil, e
	}
	files, e := os.ReadDir(src)
	if e != nil {
		return nil, nil, e
	}
	var moves []movePair
	var edits []lab.RestoredEntry
	for _, file := range files {
		name := file.Name()
		if !memberFile.MatchString(name) {
			continue
		}
		b, e := read(filepath.Join(src, name), 65536)
		if e != nil {
			return nil, nil, e
		}
		p, e := decodePlan(old, name, b)
		if e != nil {
			return nil, nil, e
		}
		if p.Phase == "revoked" || p.Phase == "removed" || denied[p.ID] {
			if e = os.Remove(filepath.Join(dst, name)); e != nil {
				return nil, nil, e
			}
			continue
		}
		if p.Phase != "active" || !p.Persistent {
			return nil, nil, errPair
		}
		before, after := *old, *next
		before.p = p
		if p.Client == "" {
			edits = append(edits, lab.RestoredEntry{ID: p.endpoint(), Old: p.EntryIP, New: c.IP, Port: p.Port})
			if p.Reverse != nil {
				edits = append(edits, lab.RestoredEntry{ID: p.routes().Reverse, Old: p.EntryIP, New: c.IP, Port: p.Port + 3})
			}
		} else if p.Host == p.EntryIP {
			p.Host = c.IP
		}
		p.EntryIP = c.IP
		p.EntryBinding = next.m.binding
		p.Assignment = p.assignment()
		after.p = p
		moves = append(moves, movePair{&before, &after})
	}
	return moves, edits, nil
}
func (m movePair) run() error {
	h := m.next
	if _, e := h.node(true, "start"); e != nil {
		return e
	}
	if e := checkExit(m.old, h, true); e != nil {
		return e
	}
	if h.p.Reverse != nil {
		if e := h.waitRegistration(); e != nil {
			return e
		}
	}
	for _, i := range []int{1, 0, 3} {
		if i == 0 && h.p.ClientSource != "" && h.p.ClientSource != h.p.Source || i == 3 && h.p.Reverse == nil {
			continue
		}
		link := h.p.routes().ReturnLink
		if i < 2 {
			link = h.p.link(i)
		}
		if _, e := lab.HopProbe(link, h.p.ExitIP, func() error { return h.witness(i) }); e != nil {
			return e
		}
	}
	return nil
}

// The old directory stays available until the new one is complete. The
// journal permits finishing a power-interrupted rename without replaying SSH.
type cutover struct{ Pair, Stage, Old string }

func finishMove(root string, j cutover) error {
	if !eligibleNode(j.Pair) || !idPattern.MatchString(j.Stage) || !idPattern.MatchString(j.Old) {
		return errStore
	}
	current := filepath.Join(root, j.Pair)
	temp := filepath.Join(root, ".move-"+j.Stage)
	old := filepath.Join(root, ".previous-"+j.Old)
	if _, e := os.Lstat(old); os.IsNotExist(e) {
		if !private(temp, true) || os.Rename(current, old) != nil {
			return errStore
		}
	}
	if _, e := os.Lstat(current); os.IsNotExist(e) {
		if os.Rename(temp, current) != nil {
			return errStore
		}
	}
	if !private(current, true) {
		return errStore
	}
	f, e := os.Open(root)
	if e != nil {
		return errStore
	}
	defer f.Close()
	return f.Sync()
}

func replaceVPS(v recovery.Vault, c BackupRequest, apply bool) error {
	if !eligibleNode(c.Pair) || !c.Fenced {
		return errTarget
	}
	_, network, zip, e := readSnapshot(v, c.Name)
	if e != nil {
		return e
	}
	denied, e := revokedIDs(v)
	if e != nil {
		return e
	}
	primary, e := controllers(filepath.Join(pairRoot, c.Pair))
	if e != nil {
		return e
	}
	dirs, e := os.ReadDir(pairRoot)
	if e != nil {
		return errPair
	}
	var journal []cutover
	var moves []movePair
	var edits []lab.RestoredEntry
	parent, e := os.MkdirTemp(pairRoot, ".prepare-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(parent)
	var subsets = NetworkImage{Version: 1, Pairs: map[string]PairImage{}}
	// A single M can have several independent E nodes. Never leave a live
	// binding for that M pointing to its former address.
	for _, dir := range dirs {
		if !dir.IsDir() || !eligibleNode(dir.Name()) {
			continue
		}
		src := filepath.Join(pairRoot, dir.Name())
		node, e := controllers(src)
		if e != nil {
			return e
		}
		if node.m.dst.Node != primary.m.dst.Node && node.m.dst.Address != primary.m.dst.Address {
			continue
		}
		if node.m.dst != primary.m.dst {
			return errStale
		}
		candidate, ok := network.Pairs[dir.Name()]
		if !ok {
			return errStale
		}
		live, e := capturePair(src, &Snapshot{}, false)
		if e != nil {
			return e
		}
		a, _ := json.Marshal(live)
		b, _ := json.Marshal(candidate)
		if digest(a) != digest(b) {
			return errStale
		}
		subsets.Pairs[dir.Name()] = candidate
		journal = append(journal, cutover{dir.Name(), randomID(), randomID()})
	}
	if len(journal) == 0 || len(journal) > 64 {
		return errPair
	}
	if e = stagePairs(parent, subsets, zip); e != nil {
		return e
	}
	for _, j := range journal {
		paths, delta, e := prepareMove(filepath.Join(pairRoot, j.Pair), filepath.Join(parent, j.Pair), c, denied)
		if e != nil {
			return e
		}
		moves = append(moves, paths...)
		edits = append(edits, delta...)
	}
	if len(moves) == 0 {
		return errPair
	}
	if _, e = lab.ReplaceEntry(edits, false); e != nil {
		return e
	}
	for _, m := range moves {
		if e = checkExit(m.old, m.next, false); e != nil {
			return e
		}
		if o, err := m.next.node(true, "inspect"); err != nil {
			if _, e = m.next.node(true, "verify"); e != nil {
				return e
			}
		} else if o.Caller != m.next.p.Source {
			return errStale
		}
	}
	if !apply {
		return nil
	}
	for _, m := range moves {
		if e = m.run(); e != nil {
			return e
		}
	}
	gen, e := lab.ReplaceEntry(edits, true)
	if e != nil {
		return e
	}
	for _, m := range moves {
		if m.next.p.Client == "" {
			m.next.p.Generation = gen
		}
		if e = m.next.save("active"); e != nil {
			return e
		}
	}
	for _, j := range journal {
		if e = os.Rename(filepath.Join(parent, j.Pair), filepath.Join(pairRoot, ".move-"+j.Stage)); e != nil {
			return e
		}
	}
	if e = saveBackupFile("cutover.json", journal); e != nil {
		return e
	}
	return resumeMove()
}
func resumeMove() error {
	path := filepath.Join(backupHome, "cutover.json")
	if _, e := os.Lstat(path); os.IsNotExist(e) {
		return nil
	}
	var journal []cutover
	if !loadBackupFile("cutover.json", &journal) || len(journal) == 0 {
		return errStore
	}
	for _, j := range journal {
		if finishMove(pairRoot, j) != nil {
			return errStore
		}
	}
	return os.Remove(path)
}
