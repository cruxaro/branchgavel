package branchgavel

import (
	"slices"
	"sort"
)

// Origin ties a ground proof clause to a catalog or request rule.
type Origin struct {
	Kind     string   `json:"kind"`
	Owner    string   `json:"owner,omitempty"`
	Release  string   `json:"release,omitempty"`
	Target   string   `json:"target,omitempty"`
	Range    string   `json:"range,omitempty"`
	Feature  string   `json:"feature,omitempty"`
	Needs    []string `json:"needs,omitempty"`
	Matching int      `json:"matching_releases,omitempty"`
}

type ground struct {
	clause []int
	origin Origin
}

type demand struct {
	pkg     string
	guards  []int
	options []int
}

type releaseVar struct {
	name    string
	release Release
	version Version
}

type featureKey struct {
	name    string
	feature string
}

type formula struct {
	facts    []ground
	demands  []demand
	names    map[string][]int
	releases map[int]releaseVar
	features map[featureKey]int
	vars     int
}

type restrictions struct {
	pinned  map[string]string
	upgrade string
	minimum Version
}

func (f *formula) variable() int {
	f.vars++
	return f.vars
}

func compile(input *indexed, policy restrictions) *formula {
	f := &formula{names: make(map[string][]int), releases: make(map[int]releaseVar), features: make(map[featureKey]int)}
	for _, p := range input.catalog.Packages {
		var supported = make(map[string][]int)
		for _, r := range input.byName[p.Name] {
			v := f.variable()
			f.names[p.Name] = append(f.names[p.Name], v)
			f.releases[v] = releaseVar{p.Name, r.release, r.version}
			for feature := range r.release.Features {
				supported[feature] = append(supported[feature], v)
			}
		}
		f.atMostOne(p.Name, f.names[p.Name])
		for _, feature := range sortedKeys(supported) {
			f.features[featureKey{p.Name, feature}] = f.variable()
			origin := Origin{Kind: "feature_support", Owner: p.Name, Feature: feature}
			f.add(origin, []int{-f.features[featureKey{p.Name, feature}]}, supported[feature])
		}
	}
	for _, root := range input.request.Roots {
		f.addDependency(input, nil, Origin{Kind: "root"}, root)
	}
	for _, pkg := range input.catalog.Packages {
		for _, variable := range f.names[pkg.Name] {
			r := f.releases[variable]
			for _, feature := range sortedKeys(r.release.Features) {
				trigger := f.features[featureKey{r.name, feature}]
				for _, implied := range r.release.Features[feature] {
					origin := Origin{Kind: "feature_implies", Owner: r.name, Release: r.release.Version, Feature: feature, Needs: []string{implied}}
					f.add(origin, []int{-variable, -trigger, f.features[featureKey{r.name, implied}]})
				}
			}
			for _, edge := range r.release.Dependencies {
				guard := []int{variable}
				if edge.When != "" {
					guard = append(guard, f.features[featureKey{r.name, edge.When}])
				}
				f.addDependency(input, guard, Origin{Kind: "dependency", Owner: r.name, Release: r.release.Version}, edge)
			}
			if keeping, exists := policy.pinned[r.name]; exists && r.release.Version != keeping {
				f.add(Origin{Kind: "keep_locked", Owner: r.name, Release: r.release.Version, Range: keeping}, []int{-variable})
			}
			if r.name == policy.upgrade && r.version.Compare(policy.minimum) <= 0 {
				f.add(Origin{Kind: "upgrade_minimum", Owner: r.name, Release: r.release.Version, Range: ">" + policy.minimum.String()}, []int{-variable})
			}
		}
	}
	return f
}

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (f *formula) add(origin Origin, terms ...[]int) {
	var clause []int
	for _, part := range terms {
		clause = append(clause, part...)
	}
	slices.Sort(clause)
	clause = slices.Compact(clause)
	for _, literal := range clause {
		if _, opposite := slices.BinarySearch(clause, -literal); opposite {
			return
		}
	}
	f.facts = append(f.facts, ground{clause, origin})
}

func (f *formula) atMostOne(name string, versions []int) {
	var possibleEarlier int
	origin := Origin{Kind: "one_version", Owner: name}
	for i, v := range versions {
		if possibleEarlier != 0 {
			f.add(origin, []int{-v, -possibleEarlier})
		}
		if i+1 != len(versions) {
			prefix := f.variable()
			f.add(origin, []int{-v, prefix})
			if possibleEarlier != 0 {
				f.add(origin, []int{-possibleEarlier, prefix})
			}
			possibleEarlier = prefix
		}
	}
}

func (f *formula) addDependency(input *indexed, guards []int, origin Origin, edge Dependency) {
	origin.Target, origin.Range, origin.Feature, origin.Needs = edge.Package, edge.Range, edge.When, edge.Features
	versionRange := input.ranges[edge.Range]
	var options []int
	for _, v := range f.names[edge.Package] {
		release := f.releases[v]
		if !versionRange.Matches(release.version) {
			continue
		}
		supported := true
		for _, feature := range edge.Features {
			if _, ok := release.release.Features[feature]; !ok {
				supported = false
				break
			}
		}
		if supported {
			options = append(options, v)
		}
	}
	origin.Matching = len(options)
	f.demandClause(guards, options, origin)
	if len(options) == 0 {
		return
	}
	for _, feature := range edge.Features {
		requested := origin
		requested.Kind = "feature_request"
		requested.Needs = []string{feature}
		f.add(requested, negated(guards), []int{f.features[featureKey{edge.Package, feature}]})
	}
}

func (f *formula) demandClause(guards, options []int, origin Origin) {
	f.add(origin, negated(guards), options)
	f.demands = append(f.demands, demand{origin.Target, guards, options})
}

func negated(lits []int) []int {
	output := make([]int, len(lits))
	for i, lit := range lits {
		output[i] = -lit
	}
	return output
}
