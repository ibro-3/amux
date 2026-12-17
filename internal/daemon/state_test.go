package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreSaveLoadRoundTrip(t *testing.T) {
	st := NewStore(t.TempDir())
	in := Meta{
		Name:      "one",
		Agent:     "cat",
		Command:   "cat",
		Dir:       "/tmp",
		Status:    StatusWorking,
		PID:       123,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := st.Save(in); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := st.Load("one")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Name != in.Name || got.Command != in.Command || got.Status != in.Status || got.Version != MetaVersion {
		t.Errorf("meta = %+v, want %+v with version %d", got, in, MetaVersion)
	}

	path := filepath.Join(st.root, "one", "meta.json")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", fi.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestStoreInvalidName(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.Save(Meta{Name: "../escape"}); err == nil {
		t.Error("path-traversal name accepted")
	}
}

func TestStoreListQuarantinesCorrupt(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.Save(Meta{Name: "good", Status: StatusWorking}); err != nil {
		t.Fatal(err)
	}

	badDir := filepath.Join(st.root, "bad")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "meta.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	newDir := filepath.Join(st.root, "newer")
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(Meta{Name: "newer", Version: MetaVersion + 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "meta.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	metas, problems := st.List()
	if len(metas) != 1 || metas[0].Name != "good" {
		t.Fatalf("metas = %+v, want only the good session", metas)
	}
	if len(problems) != 2 {
		t.Fatalf("problems = %+v, want two", problems)
	}
	var quarantined, newerReported bool
	for _, p := range problems {
		if p.Name == "bad" && p.Quarantined {
			quarantined = true
		}
		if p.Name == "newer" && !p.Quarantined {
			newerReported = true
		}
	}
	if !quarantined {
		t.Error("corrupt record not quarantined")
	}
	if !newerReported {
		t.Error("newer-schema record not reported untouched")
	}
	if _, err := os.Stat(filepath.Join(badDir, "meta.json")); !os.IsNotExist(err) {
		t.Error("corrupt file still in place")
	}
	if _, err := os.Stat(filepath.Join(newDir, "meta.json")); err != nil {
		t.Error("newer-schema file was moved")
	}
}

func TestMetaReconcile(t *testing.T) {
	self := os.Getpid()
	marker, _ := procStart(self)

	dead := Meta{Name: "dead", PID: 1 << 29, Status: StatusWorking}
	if updated, orphan := dead.Reconcile(); orphan || updated.Status != StatusCrashed {
		t.Errorf("dead reconcile = %q, orphan=%v; want crashed, false", updated.Status, orphan)
	}

	alive := Meta{Name: "alive", PID: self, StartMarker: marker, Status: StatusWorking}
	if updated, orphan := alive.Reconcile(); !orphan || updated.Status != StatusWorking {
		t.Errorf("alive reconcile = %q, orphan=%v; want working, true", updated.Status, orphan)
	}

	recycled := Meta{Name: "recycled", PID: self, StartMarker: "different-process", Status: StatusWorking}
	if updated, orphan := recycled.Reconcile(); orphan || updated.Status != StatusCrashed {
		t.Errorf("recycled reconcile = %q, orphan=%v; want crashed, false", updated.Status, orphan)
	}

	terminal := Meta{Name: "done", Status: StatusDone}
	if updated, orphan := terminal.Reconcile(); orphan || updated.Status != StatusDone {
		t.Errorf("terminal reconcile = %q, orphan=%v; want done, false", updated.Status, orphan)
	}
}

func TestRecoverFindsQuarantined(t *testing.T) {
	stateDir := t.TempDir()
	st := NewStore(stateDir)
	dir := filepath.Join(st.root, "one")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(Meta{Name: "one", Command: "cat", Status: StatusWorking})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json.corrupt-1"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	metas, _ := Recover(stateDir)
	if len(metas) != 1 || metas[0].Name != "one" || metas[0].Command != "cat" {
		t.Errorf("recover = %+v, want the quarantined record", metas)
	}
}

func TestDiscard(t *testing.T) {
	stateDir := t.TempDir()
	st := NewStore(stateDir)

	wt := filepath.Join(t.TempDir(), "session-wt")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(Meta{Name: "one", Worktree: wt}); err != nil {
		t.Fatal(err)
	}

	listed, err := Discard(stateDir, false)
	if err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if len(listed) != 1 || listed[0] != wt {
		t.Errorf("listed = %v, want [%s]", listed, wt)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "sessions")); !os.IsNotExist(err) {
		t.Error("state not discarded")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Error("worktree removed without the flag")
	}

	if err := st.Save(Meta{Name: "one", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	if _, err := Discard(stateDir, true); err != nil {
		t.Fatalf("Discard with worktrees: %v", err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Error("worktree not removed")
	}
}
