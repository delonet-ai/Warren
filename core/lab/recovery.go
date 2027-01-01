package lab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"warren/core/routing"
)

// PortableProfile contains secrets. It must never be used as a panel response.
// No generated YAML, installation identity, pending transaction or executable is imported.
type PortableProfile struct {
	Version     int
	Sequence    uint64
	Binding     Binding
	Model       routing.Model
	Settings    []routing.GroupSettings
	Credentials map[string]routing.Credential
	Lists       map[string][]string
	Feeds       []subscription
}

func exportProfile(ed *editor, seq uint64) ([]byte, error) {
	return json.Marshal(PortableProfile{1, seq, ed.binding, ed.model, ed.settings, ed.creds, ed.contents, ed.feeds})
}
func ExportProfile() ([]byte, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return nil, e
	}
	snap, e := s.Status()
	if e != nil {
		return nil, e
	}
	r := snap.Record
	if r.Pending != nil || r.Active != "" && r.Desired != r.Active {
		return nil, ErrPanelState
	}
	ed, e := openEditor(s, p, r)
	if e != nil {
		return nil, e
	}
	raw, e := exportProfile(ed, r.Sequence)
	if e != nil {
		return nil, e
	}
	end, e := s.Status()
	if e != nil || end.Record.Sequence != r.Sequence {
		return nil, ErrPanelState
	}
	return raw, nil
}

func compileRestore(raw []byte, board Binding) (*Split, error) {
	var x PortableProfile
	if len(raw) > 64<<20 || json.Unmarshal(raw, &x) != nil || x.Version != 1 || x.Sequence == 0 || x.Binding.Installation != "" || x.Binding.DeviceIdentity != "" ||
		board.LANIP != x.Binding.LANIP || board.LANPrefix != x.Binding.LANPrefix || !slices.Equal(board.Interfaces, x.Binding.Interfaces) || board.WANInterface != x.Binding.WANInterface ||
		routing.Validate(x.Model) != nil || len(x.Lists) != len(x.Model.Lists) {
		return nil, panelError("Копия несовместима с профилем или локальной сетью")
	}
	x.Binding.WANMAC = board.WANMAC
	ed := editor{binding: x.Binding, model: x.Model, settings: x.Settings, creds: x.Credentials, contents: x.Lists, feeds: x.Feeds}
	for _, ep := range x.Model.Endpoints {
		if _, ok := x.Credentials[ep.CredentialRef]; !ok {
			return nil, ErrPanelState
		}
	}
	return ed.compileProfile(0)
}

// RestoreProfile always publishes a new disabled generation through the first-install path.
func RestoreProfile(raw []byte, apply bool) (string, error) {
	b, e := setupBinding()
	if e != nil {
		return "", e
	}
	next, e := compileRestore(raw, b)
	if e != nil {
		return "", e
	}
	if !apply {
		return "", nil
	}
	g, e := next.Install(SetupEngine)
	if e != nil {
		return "", e
	}
	_ = os.Remove(SetupEngine)
	_ = os.Remove(filepath.Dir(SetupEngine))
	return g.ID, nil
}

// ReplaceEntry changes only paths whose identity and old port match the
// verified pair. It also works before first activation after a clean restore.
type RestoredEntry struct {
	ID, Old, New string
	Port         int
}

func replaceAddresses(m *routing.Model, updates []RestoredEntry) (bool, error) {
	changed := false
	for _, u := range updates {
		found := false
		for i, e := range m.Endpoints {
			if e.ID != u.ID {
				continue
			}
			found = true
			if e.Port != u.Port || e.Server != u.Old && e.Server != u.New {
				return false, ErrPanelState
			}
			if e.Server != u.New {
				m.Endpoints[i].Server = u.New
				changed = true
			}
		}
		if !found {
			return false, ErrPanelState
		}
	}
	return changed, nil
}
func ReplaceEntry(updates []RestoredEntry, apply bool) (string, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", e
	}
	snap, e := s.Status()
	if e != nil {
		return "", e
	}
	r := snap.Record
	if r.Pending != nil || r.Active != "" && r.Active != r.Desired {
		return "", ErrPanelState
	}
	ed, e := openEditor(s, p, r)
	if e != nil {
		return "", e
	}
	changed, e := replaceAddresses(&ed.model, updates)
	if e != nil {
		return "", e
	}
	if !changed {
		return r.Desired, nil
	}
	next, e := ed.compileProfile(r.Sequence)
	if e != nil || !apply {
		return "", e
	}
	gen, e := next.stage(s, filepath.Join(PersistentRoot, "objects", PatchedEngineSHA256, "mihomo"), r.Revision)
	if e != nil {
		return "", e
	}
	if r.Active != "" {
		if e = HopApply(gen.ID); e != nil {
			return "", e
		}
	}
	return gen.ID, nil
}

func VerifyProfile(raw []byte) error {
	var x PortableProfile
	if len(raw) > 64<<20 || json.Unmarshal(raw, &x) != nil {
		return ErrPanelState
	}
	for _, feed := range x.Feeds {
		if !feed.valid() {
			return ErrPanelState
		}
	}
	_, e := compileRestore(raw, x.Binding)
	return e
}
