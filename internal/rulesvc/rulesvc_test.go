package rulesvc

import (
	"os"
	"path/filepath"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(filepath.Join(t.TempDir(), "rule-sources.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

func TestGetMissingIsEmptyNotAnError(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Get("c19757c2f38c407b")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "" {
		t.Errorf("Get on an unknown network = %q, want empty", got)
	}
}

func TestSetAndGetPreservesScriptExactly(t *testing.T) {
	s := newTestStore(t)
	// Comments, blank lines, tabs and a trailing newline all have to
	// survive -- keeping them is the entire point of this store.
	script := "#\n# why this exists\n#\naccept\n\tethertype arp\n;\n\naccept;\t# catch-all\n"

	if err := s.Set("nw1", script); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := s.Get("nw1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != script {
		t.Errorf("script changed in storage\n got: %q\nwant: %q", got, script)
	}
}

func TestSetOverwrites(t *testing.T) {
	s := newTestStore(t)
	_ = s.Set("nw1", "accept;\n")
	if err := s.Set("nw1", "drop;\n"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, _ := s.Get("nw1")
	if got != "drop;\n" {
		t.Errorf("Get = %q, want the second script", got)
	}
}

func TestNetworksAreIndependent(t *testing.T) {
	s := newTestStore(t)
	_ = s.Set("nw1", "accept;\n")
	_ = s.Set("nw2", "drop;\n")

	if got, _ := s.Get("nw1"); got != "accept;\n" {
		t.Errorf("nw1 = %q, want its own script", got)
	}
	if got, _ := s.Get("nw2"); got != "drop;\n" {
		t.Errorf("nw2 = %q, want its own script", got)
	}
}

func TestDelete(t *testing.T) {
	s := newTestStore(t)
	_ = s.Set("nw1", "accept;\n")
	_ = s.Set("nw2", "drop;\n")

	if err := s.Delete("nw1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got, _ := s.Get("nw1"); got != "" {
		t.Errorf("nw1 after Delete = %q, want empty", got)
	}
	if got, _ := s.Get("nw2"); got != "drop;\n" {
		t.Errorf("Delete removed the wrong network's script; nw2 = %q", got)
	}

	// Deleting what is not there is a no-op, so cleanup paths do not
	// have to check first.
	if err := s.Delete("nw1"); err != nil {
		t.Errorf("Delete on a missing network: %v", err)
	}
}

func TestPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rule-sources.json")

	first, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := first.Set("nw1", "accept;\n"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	second, err := NewStore(path)
	if err != nil {
		t.Fatalf("reopening: %v", err)
	}
	if got, _ := second.Get("nw1"); got != "accept;\n" {
		t.Errorf("after reopen, nw1 = %q, want the stored script", got)
	}
}

// TestFileIsNotWorldReadable: rule scripts describe a network's access
// control and routinely name internal subnets, so they are no more
// public than the rest of ztpanel's state.
func TestFileIsNotWorldReadable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rule-sources.json")
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := s.Set("nw1", "accept;\n"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %04o, want 0600", perm)
	}
}
