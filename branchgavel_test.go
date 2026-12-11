package branchgavel

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSemVerAndRanges(t *testing.T) {
	chain := strings.Fields("1.0.0-alpha 1.0.0-alpha.1 1.0.0-alpha.beta 1.0.0-beta 1.0.0-beta.2 1.0.0-beta.11 1.0.0-rc.1 1.0.0")
	for i := 1; i < len(chain); i++ {
		a, b := mustVersion(t, chain[i-1]), mustVersion(t, chain[i])
		if a.Compare(b) >= 0 {
			t.Fatalf("%s does not precede %s", a, b)
		}
	}
	if mustVersion(t, "1.0.0+001").Compare(mustVersion(t, "1.0.0+other")) != 0 {
		t.Fatal("build metadata changed precedence")
	}
	for _, bad := range []string{"01.0.0", "1.0", "1.0.0-01", "1.0.0+", "1.0.0-ä", "1.0.0-alpha..1"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("accepted malformed %q", bad)
		}
	}
	for _, test := range []struct {
		spec, version string
		want          bool
	}{
		{"^0.0.3", "0.0.4", false}, {"^0.2.3", "0.2.8", true}, {"^0.2.3", "0.3.0", false},
		{"^2.1.0", "2.9.0", true}, {"~1.4.2", "1.5.0", false}, {"~1.4.2", "1.4.9", true},
		{">=1.0.0 <2.0.0 || >=3.0.0", "2.5.5", false},
		{">=1.0.0-alpha <2.0.0", "1.0.0-beta", true}, {">=1.0.0-alpha <2.0.0", "1.1.0-alpha", false},
		{">=1.0.0-alpha <1.0.0-alpha.2 || >=1.0.0-alpha.9", "1.0.0-alpha.3", false},
		{"*", "2.0.0-rc.1", false}, {"=1.0.0+one", "1.0.0+two", true},
		{"^18446744073709551615.0.0", "18446744073709551615.2.0", true},
	} {
		r, err := ParseRange(test.spec)
		if err != nil || r.Matches(mustVersion(t, test.version)) != test.want {
			t.Errorf("%q on %q expected %v (%v)", test.spec, test.version, test.want, err)
		}
	}
}

func mustVersion(t *testing.T, s string) Version {
	t.Helper()
	v, err := ParseVersion(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func dep(name, rangeStr string) Dependency { return Dependency{Package: name, Range: rangeStr} }
func release(version string, deps ...Dependency) Release {
	return Release{Version: version, Dependencies: deps}
}
func pkg(name string, releases ...Release) Package { return Package{Name: name, Releases: releases} }
func request(deps ...Dependency) Request           { return Request{Schema: 1, Roots: deps} }
func catalog(packages ...Package) Catalog          { return Catalog{Schema: 1, Packages: packages} }

func TestConflictProofAndLimits(t *testing.T) {
	r := request(dep("left", "*"), dep("right", "*"))
	c := catalog(pkg("left", release("1.0.0", dep("common", "=1.0.0"))),
		pkg("right", release("1.0.0", dep("common", "=2.0.0"))),
		pkg("common", release("1.0.0"), release("2.0.0")))
	answer, err := Resolve(context.Background(), c, r, Limits{})
	if err != nil || answer.Status != Unsatisfiable || answer.Proof == nil || len(answer.Proof.Steps) == 0 {
		t.Fatalf("want derived proof, got %+v (%v)", answer, err)
	}
	if err := VerifyProof(context.Background(), c, r, *answer.Proof); err != nil {
		t.Fatal(err)
	}
	mutated := *answer.Proof
	mutated.Sources = slices.Clone(mutated.Sources)
	mutated.Sources[0].Origin.Kind = "changed"
	if VerifyProof(context.Background(), c, r, mutated) == nil {
		t.Fatal("accepted altered proof explanation")
	}
	mutated = *answer.Proof
	mutated.Steps = slices.Clone(mutated.Steps)
	mutated.Steps[0].Pivot = 0
	if VerifyProof(context.Background(), c, r, mutated) == nil {
		t.Fatal("accepted invalid resolution pivot")
	}
	for _, threshold := range []Limits{{Work: 1}, {Timeout: time.Nanosecond}, {ProofSteps: 1}} {
		out, err := Resolve(context.Background(), c, r, threshold)
		if err != nil || out.Status != Indeterminate || out.Proof != nil {
			t.Fatalf("budget reported %+v (%v)", out, err)
		}
	}
	without := request(dep("absent", "*"))
	answer, err = Resolve(context.Background(), c, without, Limits{})
	if err != nil || answer.Status != Unsatisfiable || VerifyProof(context.Background(), c, without, *answer.Proof) != nil {
		t.Fatalf("missing package not proven %+v (%v)", answer, err)
	}
}

func TestReflexiveRulesCannotStrengthenProofs(t *testing.T) {
	for _, parents := range [][2][]int{
		{{-1, 1}, {-1}},
		{{-1}, {-1, 1}},
	} {
		if _, err := checkedResolution(parents[0], parents[1], 1); err == nil {
			t.Fatal("proof replay accepted two polarities in a parent")
		}
		if _, err := resolveClauses(parents[0], parents[1], 1); err == nil {
			t.Fatal("search resolver accepted two polarities in a parent")
		}
	}
	c := catalog(pkg("self", release("1.0.0", dep("self", "*"))))
	r := request(dep("self", "*"))
	input, err := prepare(c, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, ground := range compile(input, restrictions{}).facts {
		for _, literal := range ground.clause {
			if slices.Contains(ground.clause, -literal) {
				t.Fatal("a ground fact contains complementary literals")
			}
		}
	}
	result, err := Resolve(context.Background(), c, r, Limits{})
	if err != nil || result.Status != Resolved || len(result.Lock.Entries) != 1 {
		t.Fatalf("reflexive dependency failed: %+v (%v)", result, err)
	}
}

func TestFeatureClosureAndLockValidation(t *testing.T) {
	base := release("1.0.0", Dependency{Package: "plugin", Range: "*", When: "codec"}, dep("common", "*"))
	base.Features = map[string][]string{"ui": {"codec"}, "codec": {"ui"}, "off": nil}
	plugin := release("1.0.0", Dependency{Package: "app", Range: "*", Features: []string{"codec"}})
	c := catalog(pkg("app", base), pkg("plugin", plugin), pkg("common", release("1.0.0")))
	r := request(Dependency{Package: "app", Range: "*", Features: []string{"ui"}})
	first, err := Resolve(context.Background(), c, r, Limits{})
	if err != nil || first.Status != Resolved || ValidateLock(c, r, *first.Lock) != nil {
		t.Fatalf("bad lock %+v (%v)", first, err)
	}
	if want := []string{"codec", "ui"}; !slices.Equal(first.Lock.Entries[0].Features, want) {
		t.Fatalf("wrong feature closure %+v", first.Lock)
	}
	reordered := catalog(c.Packages[2], c.Packages[1], c.Packages[0])
	second, err := Resolve(context.Background(), reordered, r, Limits{})
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("resolution depends on input order: %+v (%v)", second, err)
	}
	off := request(dep("app", "*"))
	other, err := Resolve(context.Background(), c, off, Limits{})
	if err != nil || other.Status != Resolved || len(other.Lock.Entries) != 2 {
		t.Fatalf("inactive optional dependency was selected: %+v (%v)", other, err)
	}
	changed := *first.Lock
	changed.Entries = slices.Clone(changed.Entries)
	changed.Entries[0].Features = []string{"codec", "off", "ui"}
	if ValidateLock(c, r, changed) == nil {
		t.Fatal("validator accepted orphan feature")
	}
	changed.Entries = changed.Entries[:len(changed.Entries)-1]
	if ValidateLock(c, r, changed) == nil {
		t.Fatal("validator accepted missing reachable package")
	}
}

func backjumpFixture() (Catalog, Request) {
	c := catalog(
		pkg("a", release("2.0.0", dep("x", "<=3.0.0")), release("1.0.0")),
		pkg("m", release("2.0.0"), release("1.0.0")),
		pkg("z", release("2.0.0", dep("x", ">=4.0.0")), release("1.0.0")),
		pkg("x", release("1.0.0"), release("2.0.0"), release("3.0.0"), release("4.0.0"), release("5.0.0"), release("6.0.0")),
	)
	r := request(dep("a", "*"), dep("m", "*"), dep("z", "*"))
	return c, r
}

func TestBackjumpSkipsIrrelevantChoice(t *testing.T) {
	c, r := backjumpFixture()
	got, err := Resolve(context.Background(), c, r, Limits{})
	if err != nil || got.Status != Resolved || got.Stats.Backjumps < 1 || got.Stats.LargestJump < 2 || got.Stats.Learned < 1 {
		t.Fatalf("expected conflict-driven rollback, got %+v (%v)", got, err)
	}
}

func TestUpgradeReplaysBaselineAndPreservesPins(t *testing.T) {
	old := catalog(pkg("app", release("1.0.0", dep("core", "=1.0.0"))), pkg("core", release("1.0.0")))
	current := catalog(
		pkg("app", old.Packages[0].Releases[0], release("2.0.0", dep("core", "=2.0.0")), release("3.0.0", dep("core", "=3.0.0"))),
		pkg("core", release("1.0.0"), release("2.0.0")),
	)
	r := request(dep("app", "*"))
	original, err := Resolve(context.Background(), old, r, Limits{})
	if err != nil || original.Status != Resolved {
		t.Fatalf("%+v %v", original, err)
	}
	pinned := UpgradeRequest{Target: "app"}
	blocked, err := Upgrade(context.Background(), old, current, r, *original.Lock, pinned, Limits{})
	if err != nil || blocked.Result.Status != Unsatisfiable ||
		VerifyUpgradeProof(context.Background(), old, current, r, *original.Lock, pinned, *blocked.Result.Proof) != nil {
		t.Fatalf("pinned upgrade: %+v (%v)", blocked, err)
	}
	moves := UpgradeRequest{Target: "app", AllowChanges: true}
	plan, err := Upgrade(context.Background(), old, current, r, *original.Lock, moves, Limits{})
	if err != nil || plan.Result.Status != Resolved ||
		plan.Result.Lock.Entries[0].Version != "2.0.0" || len(plan.Changes) != 2 ||
		ValidateLock(current, r, *plan.Result.Lock) != nil {
		t.Fatalf("upgrade: %+v (%v)", plan, err)
	}
}

func TestNPMProjection(t *testing.T) {
	const input = `{"name":"@sample/tool","dist-tags":{"latest":"1.2.0"},"versions":{"1.2.0":{"name":"@sample/tool","version":"1.2.0","dependencies":{"parser":"^1.1.0"},"dist":{"tarball":"https://example.invalid/tool.tgz"}}}}`
	result, err := ImportNPM(strings.NewReader(input), "1.2.0")
	if err != nil || result.Packages[0].Releases[0].Dependencies[0].Package != "parser" {
		t.Fatalf("metadata projection: %+v (%v)", result, err)
	}
	restricted := strings.Replace(input, `"dist":`, `"optionalDependencies":{"trace":"1.0.0"},"dist":`, 1)
	if _, err := ImportNPM(strings.NewReader(restricted), ""); err == nil {
		t.Fatal("silently discarded npm optional semantics")
	}
	if _, err := DecodeCatalog(strings.NewReader(`{"schema":1,"schema":2,"packages":[]}`)); err == nil {
		t.Fatal("accepted duplicate keys")
	}
	if _, err := DecodeCatalog(strings.NewReader(`{"schema":1,"Schema":2,"packages":[]}`)); err == nil {
		t.Fatal("accepted duplicate field aliases")
	}
	if _, err := DecodeCatalog(strings.NewReader(`{"schema":1,"ſchema":2,"packages":[]}`)); err == nil {
		t.Fatal("accepted Unicode field aliases")
	}
}

func FuzzCatalogDecode(f *testing.F) {
	f.Add([]byte(`{"schema":1,"packages":[{"name":"codec","releases":[{"version":"1.0.0"}]}]}`))
	f.Add([]byte(`{"schema":1,"Schema":2,"packages":[]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		raw, err := DecodeCatalog(strings.NewReader(string(data)))
		if err != nil {
			return
		}
		normalized, err := NormalizeCatalog(raw)
		if err != nil {
			return
		}
		second, err := NormalizeCatalog(normalized)
		if err != nil || !reflect.DeepEqual(normalized, second) {
			t.Fatalf("normalization changed on repeat: %v", err)
		}
	})
}

func TestExhaustiveFiniteCatalogs(t *testing.T) {
	rng := rand.New(rand.NewSource(372))
	names := []string{"oak", "ash", "elm", "yew"}
	for test := 0; test < 320; test++ {
		var c Catalog
		c.Schema = 1
		randomDep := func() Dependency {
			choices := []string{"*", "=1.0.0", "=2.0.0"}
			edge := dep(names[rng.Intn(4)], choices[rng.Intn(len(choices))])
			if rng.Intn(5) == 0 {
				edge.Features = []string{"extra"}
			}
			return edge
		}
		for _, name := range names {
			var releases []Release
			for i := 1; i <= 2; i++ {
				r := release(fmt.Sprintf("%d.0.0", i))
				if rng.Intn(2) == 0 {
					r.Features = map[string][]string{"extra": nil}
				}
				for n := rng.Intn(3); n > 0; n-- {
					edge := randomDep()
					if len(r.Features) != 0 && rng.Intn(2) == 0 {
						edge.When = "extra"
					}
					if !slices.ContainsFunc(r.Dependencies, func(old Dependency) bool { return reflect.DeepEqual(old, edge) }) {
						r.Dependencies = append(r.Dependencies, edge)
					}
				}
				releases = append(releases, r)
			}
			c.Packages = append(c.Packages, pkg(name, releases...))
		}
		r := request(randomDep())
		answer, err := Resolve(context.Background(), c, r, Limits{})
		want := oracle(c, r)
		if err != nil || answer.Status == Indeterminate || (answer.Status == Resolved) != want {
			b, _ := json.Marshal(c)
			t.Fatalf("trial %d expected %v, got %+v (%v) catalog=%s request=%+v", test, want, answer, err, b, r)
		}
		if answer.Lock != nil {
			if err := ValidateLock(c, r, *answer.Lock); err != nil {
				t.Fatalf("trial %d: %v", test, err)
			}
		} else if err := VerifyProof(context.Background(), c, r, *answer.Proof); err != nil {
			t.Fatalf("trial %d invalid proof: %v", test, err)
		}
	}
}

func oracle(c Catalog, r Request) bool {
	chosen := make(map[string]Release)
	var enumerate func(int) bool
	enumerate = func(offset int) bool {
		if offset == len(c.Packages) {
			return replayConcrete(chosen, r)
		}
		p := c.Packages[offset]
		if enumerate(offset + 1) {
			return true
		}
		for _, v := range p.Releases {
			chosen[p.Name] = v
			if enumerate(offset + 1) {
				return true
			}
		}
		delete(chosen, p.Name)
		return false
	}
	return enumerate(0)
}

// This exhaustive oracle evaluates complete assignments with a repeated
// concrete-closure pass. It shares no clauses, propagation or proof code.
func replayConcrete(selected map[string]Release, r Request) bool {
	required := make(map[string]map[string]bool)
	changed := false
	require := func(edge Dependency) bool {
		ver, found := selected[edge.Package]
		if !found || (edge.Range != "*" && ver.Version != strings.TrimPrefix(edge.Range, "=")) {
			return false
		}
		if required[edge.Package] == nil {
			required[edge.Package] = make(map[string]bool)
			changed = true
		}
		for _, f := range edge.Features {
			if _, ok := ver.Features[f]; !ok {
				return false
			}
			if !required[edge.Package][f] {
				required[edge.Package][f] = true
				changed = true
			}
		}
		return true
	}
	for _, root := range r.Roots {
		if !require(root) {
			return false
		}
	}
	for changed {
		changed = false
		for name, flags := range required {
			ver := selected[name]
			for _, e := range ver.Dependencies {
				if (e.When == "" || flags[e.When]) && !require(e) {
					return false
				}
			}
		}
	}
	return len(required) == len(selected)
}

func BenchmarkResolution(b *testing.B) {
	var chain Catalog
	chain.Schema = 1
	for i := 0; i < 96; i++ {
		name := fmt.Sprintf("node-%02d", i)
		next := release("1.0.0")
		if i < 95 {
			next.Dependencies = []Dependency{dep(fmt.Sprintf("node-%02d", i+1), "*")}
		}
		chain.Packages = append(chain.Packages, pkg(name, next))
	}
	b.Run("DependencyChain96", func(b *testing.B) {
		r := request(dep("node-00", "*"))
		for b.Loop() {
			out, err := Resolve(context.Background(), chain, r, Limits{})
			if err != nil || out.Status != Resolved {
				b.Fatal(out, err)
			}
		}
	})
	b.Run("ConflictingDiamond", func(b *testing.B) {
		r := request(dep("left", "*"), dep("right", "*"))
		c := catalog(pkg("left", release("1.0.0", dep("common", "=1.0.0"))),
			pkg("right", release("1.0.0", dep("common", "=2.0.0"))),
			pkg("common", release("1.0.0"), release("2.0.0")))
		for b.Loop() {
			out, err := Resolve(context.Background(), c, r, Limits{})
			if err != nil || out.Status != Unsatisfiable {
				b.Fatal(out, err)
			}
		}
	})
	b.Run("ConflictBackjump", func(b *testing.B) {
		c, r := backjumpFixture()
		var stats Stats
		for b.Loop() {
			out, err := Resolve(context.Background(), c, r, Limits{})
			if err != nil || out.Status != Resolved || out.Stats.Backjumps == 0 {
				b.Fatal(out, err)
			}
			stats = out.Stats
		}
		b.ReportMetric(float64(stats.Work), "work/op")
		b.ReportMetric(float64(stats.Backjumps), "backjumps/op")
	})
}
