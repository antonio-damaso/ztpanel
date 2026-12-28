package zrules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestCorpus compiles real rule scripts and compares the result against
// the rule arrays a production controller actually holds for them.
//
// The corpus is not in this repository: it is operator data that tends
// to contain internal subnets and port assignments. Point ZRULES_CORPUS
// at a directory of "<name>.rules" / "<name>.expected.json" pairs to run
// it; without that the test is skipped.
func TestCorpus(t *testing.T) {
	dir := os.Getenv("ZRULES_CORPUS")
	if dir == "" {
		t.Skip("set ZRULES_CORPUS to a directory of .rules/.expected.json pairs to run")
	}

	scripts, err := filepath.Glob(filepath.Join(dir, "*.rules"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no .rules files in %s (err=%v)", dir, err)
	}

	for _, script := range scripts {
		name := filepath.Base(script)
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(script)
			if err != nil {
				t.Fatal(err)
			}
			wantRaw, err := os.ReadFile(script[:len(script)-len(".rules")] + ".expected.json")
			if err != nil {
				t.Fatal(err)
			}

			var want []Rule
			if err := json.Unmarshal(wantRaw, &want); err != nil {
				t.Fatal(err)
			}

			got, err := Compile(string(src))
			if err != nil {
				t.Fatalf("compile: %v", err)
			}

			// Round-trip through JSON so both sides have the same
			// numeric representation before comparing.
			normalised := make([]Rule, 0, len(got))
			gotRaw, _ := json.Marshal(got)
			if err := json.Unmarshal(gotRaw, &normalised); err != nil {
				t.Fatal(err)
			}

			if len(normalised) != len(want) {
				t.Fatalf("got %d rules, controller has %d", len(normalised), len(want))
			}
			for i := range want {
				if !reflect.DeepEqual(normalised[i], want[i]) {
					t.Errorf("rule %d differs\n got: %v\nwant: %v", i, normalised[i], want[i])
				}
			}
		})
	}
}

// TestCorpusRoundTrip checks that decompiling a controller's rules and
// compiling the result back yields the same array. This is the path an
// operator takes when editing a network that was migrated from another
// controller, where no source text was ever stored.
func TestCorpusRoundTrip(t *testing.T) {
	dir := os.Getenv("ZRULES_CORPUS")
	if dir == "" {
		t.Skip("set ZRULES_CORPUS to a directory of .rules/.expected.json pairs to run")
	}

	expected, _ := filepath.Glob(filepath.Join(dir, "*.expected.json"))
	for _, path := range expected {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var want []Rule
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}

			got, err := Compile(Decompile(want))
			if err != nil {
				t.Fatalf("recompiling decompiled output: %v", err)
			}

			normalised := make([]Rule, 0, len(got))
			gotRaw, _ := json.Marshal(got)
			_ = json.Unmarshal(gotRaw, &normalised)

			if len(normalised) != len(want) {
				t.Fatalf("round-trip produced %d rules, started with %d\n%s", len(normalised), len(want), Decompile(want))
			}
			for i := range want {
				if !reflect.DeepEqual(normalised[i], want[i]) {
					t.Errorf("rule %d changed on round-trip\n got: %v\nwant: %v", i, normalised[i], want[i])
				}
			}
		})
	}
}
