// Package rulesvc keeps the human-written form of a network's flow
// rules: the script, with its comments and formatting.
//
// The controller stores flow rules only in compiled form. Some
// controller versions also keep the script that produced them in a
// "rulesSource" field, but many silently drop it -- including the
// version this was first run against. Without somewhere else to put it,
// every reload would hand the operator a reconstructed script and throw
// away the comments explaining why each rule exists.
//
// So ztpanel keeps its own copy, the same way it keeps organizations
// the controller has no concept of. The compiled rules on the
// controller stay authoritative: a stored script is only ever offered
// for editing after it has been checked to still compile to them.
package rulesvc

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
)

type store struct {
	// Sources maps a ZeroTier network ID to its rules script.
	Sources map[string]string `json:"sources"`
}

type Store struct {
	path string
	mu   sync.Mutex
}

func NewStore(path string) (*Store, error) {
	s := &Store{path: path}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := s.save(store{Sources: map[string]string{}}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) load() (store, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return store{}, err
	}
	var st store
	if err := json.Unmarshal(b, &st); err != nil {
		return store{}, err
	}
	if st.Sources == nil {
		st.Sources = map[string]string{}
	}
	return st, nil
}

func (s *Store) save(st store) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, b, 0o600)
}

// Get returns the stored script for a network, or an empty string when
// none has been stored. A missing entry is not an error: most networks
// will not have one until they are edited for the first time.
func (s *Store) Get(networkID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return "", err
	}
	return st.Sources[networkID], nil
}

func (s *Store) Set(networkID, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return err
	}
	st.Sources[networkID] = source
	return s.save(st)
}

// Delete drops a network's stored script, so deleting and later
// recreating a network under the same ID does not resurrect rules text
// that no longer describes it.
func (s *Store) Delete(networkID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return err
	}
	if _, ok := st.Sources[networkID]; !ok {
		return nil
	}
	delete(st.Sources, networkID)
	return s.save(st)
}
