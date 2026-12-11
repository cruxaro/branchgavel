package branchgavel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxDocument = 4 << 20
	maxPackages = 512
	maxReleases = 8192
	maxEdges    = 32768
)

// Catalog contains the supported releases for one offline resolution universe.
type Catalog struct {
	Schema   int       `json:"schema"`
	Packages []Package `json:"packages"`
}

// Package groups release records for one global version domain.
type Package struct {
	Name     string    `json:"name"`
	Releases []Release `json:"releases"`
}

// Release describes ordinary dependencies and declarative feature rules.
type Release struct {
	Version      string              `json:"version"`
	Dependencies []Dependency        `json:"dependencies,omitempty"`
	Features     map[string][]string `json:"features,omitempty"`
}

// Dependency requests a package, range, and feature set. When gates a
// release-owned optional dependency on a feature of its owner.
type Dependency struct {
	Package  string   `json:"package"`
	Range    string   `json:"range"`
	Features []string `json:"features,omitempty"`
	When     string   `json:"when,omitempty"`
}

// Request declares the roots that must be present in the resulting lock.
type Request struct {
	Schema int          `json:"schema"`
	Roots  []Dependency `json:"roots"`
}

type candidate struct {
	release Release
	version Version
}

type indexed struct {
	catalog Catalog
	request Request
	byName  map[string][]candidate
	ranges  map[string]Range
	catHash string
	reqHash string
}

func DecodeCatalog(reader io.Reader) (Catalog, error) {
	var catalog Catalog
	err := decode(reader, &catalog)
	return catalog, err
}

func DecodeRequest(reader io.Reader) (Request, error) {
	var request Request
	err := decode(reader, &request)
	return request, err
}

func decode(r io.Reader, output any) error {
	return decodeSized(r, output, maxDocument)
}

func decodeSized(r io.Reader, output any, maxBytes int) error {
	data, err := readJSON(r, maxBytes, true)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	return nil
}

func readBounded(r io.Reader) ([]byte, error) {
	return readJSON(r, maxDocument, false)
}

func readJSON(r io.Reader, maxBytes int, matchAliases bool) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes || !utf8.Valid(data) {
		return nil, fmt.Errorf("document must be UTF-8 and at most %d bytes", maxBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := uniqueJSON(decoder, 0, matchAliases); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("expected a single JSON document")
	}
	return data, nil
}

func uniqueJSON(decoder *json.Decoder, depth int, matchAliases bool) error {
	if depth > 16 {
		return errors.New("JSON nesting exceeds 16")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]struct{})
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("invalid JSON member")
			}
			if matchAliases {
				for _, ch := range name {
					if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' ||
						ch == '_' || ch == '-' || ch == '.') {
						return fmt.Errorf("invalid native JSON member %q", name)
					}
				}
			}
			if _, duplicate := seen[name]; duplicate {
				return fmt.Errorf("duplicate JSON member %q", name)
			}
			seen[name] = struct{}{}
			if err := uniqueJSON(decoder, depth+1, matchAliases); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
	case json.Delim('['):
		for decoder.More() {
			if err := uniqueJSON(decoder, depth+1, matchAliases); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
	}
	return err
}

// NormalizeCatalog returns a stable validated catalog without changing input.
func NormalizeCatalog(c Catalog) (Catalog, error) {
	index, err := prepare(c, Request{Schema: 1})
	if err != nil {
		return Catalog{}, err
	}
	return index.catalog, nil
}

func prepare(c Catalog, r Request) (*indexed, error) {
	if c.Schema != 1 || r.Schema != 1 || len(c.Packages) > maxPackages || len(r.Roots) > maxPackages {
		return nil, errors.New("catalog and request must use schema 1 within package and root limits")
	}
	index := &indexed{
		catalog: Catalog{Schema: 1, Packages: make([]Package, 0, len(c.Packages))},
		request: Request{Schema: 1},
		byName:  make(map[string][]candidate), ranges: make(map[string]Range),
	}
	versions, edges, declared := 0, len(r.Roots), 0
	for _, edge := range r.Roots {
		edges += len(edge.Features)
	}
	for _, packageInput := range c.Packages {
		if !packageName(packageInput.Name) || len(packageInput.Releases) > 64 {
			return nil, fmt.Errorf("invalid package name or release count for %q", packageInput.Name)
		}
		if _, duplicate := index.byName[packageInput.Name]; duplicate {
			return nil, fmt.Errorf("duplicate package %q", packageInput.Name)
		}
		pkg := Package{Name: packageInput.Name, Releases: make([]Release, 0, len(packageInput.Releases))}
		items := make([]candidate, 0, len(packageInput.Releases))
		seen := make(map[string]bool)
		for _, input := range packageInput.Releases {
			versions++
			edges += len(input.Dependencies)
			for _, edge := range input.Dependencies {
				edges += len(edge.Features)
			}
			declared += len(input.Features)
			if versions > maxReleases || edges > maxEdges || declared > maxEdges || len(input.Features) > 32 {
				return nil, errors.New("catalog exceeds global metadata limits")
			}
			version, err := ParseVersion(input.Version)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", pkg.Name, err)
			}
			if seen[input.Version] {
				return nil, fmt.Errorf("duplicate release %s@%s", pkg.Name, input.Version)
			}
			seen[input.Version] = true
			release := Release{Version: input.Version}
			if len(input.Features) != 0 {
				release.Features = make(map[string][]string, len(input.Features))
			}
			for name, implications := range input.Features {
				if !identifier(name) || len(implications) > 32 {
					return nil, fmt.Errorf("invalid feature in %s@%s", pkg.Name, version)
				}
				edges += len(implications)
				if edges > maxEdges {
					return nil, errors.New("catalog exceeds rule limits")
				}
				normalized, err := features(implications)
				if err != nil {
					return nil, err
				}
				for _, implied := range normalized {
					if _, declared := input.Features[implied]; !declared {
						return nil, fmt.Errorf("feature %s of %s@%s refers to missing %s", name, pkg.Name, version, implied)
					}
				}
				release.Features[name] = normalized
			}
			release.Dependencies, err = index.deps(input.Dependencies, input.Features)
			if err != nil {
				return nil, fmt.Errorf("%s@%s: %w", pkg.Name, version, err)
			}
			items = append(items, candidate{release, version})
		}
		sort.Slice(items, func(i, j int) bool {
			if order := items[i].version.Compare(items[j].version); order != 0 {
				return order > 0
			}
			return items[i].release.Version < items[j].release.Version
		})
		for _, item := range items {
			pkg.Releases = append(pkg.Releases, item.release)
		}
		index.byName[pkg.Name] = items
		index.catalog.Packages = append(index.catalog.Packages, pkg)
	}
	var err error
	index.request.Roots, err = index.deps(r.Roots, nil)
	if err != nil {
		return nil, fmt.Errorf("roots: %w", err)
	}
	sort.Slice(index.catalog.Packages, func(i, j int) bool {
		return index.catalog.Packages[i].Name < index.catalog.Packages[j].Name
	})
	index.catHash = digest(index.catalog)
	index.reqHash = digest(index.request)
	return index, nil
}

func (i *indexed) deps(input []Dependency, declared map[string][]string) ([]Dependency, error) {
	result := make([]Dependency, 0, len(input))
	for _, dep := range input {
		if !packageName(dep.Package) {
			return nil, fmt.Errorf("invalid dependency name %q", dep.Package)
		}
		if dep.When != "" {
			if _, ok := declared[dep.When]; !ok {
				return nil, fmt.Errorf("guard feature %q is undeclared", dep.When)
			}
		}
		if len(dep.Range) > 256 {
			return nil, errors.New("range exceeds 256 bytes")
		}
		arms := strings.Split(dep.Range, "||")
		for n := range arms {
			arms[n] = strings.Join(strings.Fields(arms[n]), " ")
		}
		dep.Range = strings.Join(arms, " || ")
		if _, known := i.ranges[dep.Range]; !known {
			r, err := ParseRange(dep.Range)
			if err != nil {
				return nil, err
			}
			i.ranges[dep.Range] = r
		}
		var err error
		dep.Features, err = features(dep.Features)
		if err != nil {
			return nil, err
		}
		result = append(result, dep)
	}
	key := func(d Dependency) string {
		return d.Package + "\x00" + d.Range + "\x00" + d.When + "\x00" + strings.Join(d.Features, ",")
	}
	sort.Slice(result, func(a, b int) bool { return key(result[a]) < key(result[b]) })
	for n := 1; n < len(result); n++ {
		if key(result[n-1]) == key(result[n]) {
			return nil, fmt.Errorf("duplicate dependency on %q with range %q", result[n].Package, result[n].Range)
		}
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func features(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if len(names) > 32 {
		return nil, errors.New("too many requested features")
	}
	result := append([]string(nil), names...)
	sort.Strings(result)
	for n, name := range result {
		if !identifier(name) || (n > 0 && result[n-1] == name) {
			return nil, fmt.Errorf("invalid or duplicate feature %q", name)
		}
	}
	return result, nil
}

func packageName(s string) bool {
	if scope, name, found := strings.Cut(strings.TrimPrefix(s, "@"), "/"); found {
		return strings.HasPrefix(s, "@") && identifier(scope) && identifier(name)
	}
	return identifier(s)
}

func identifier(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for n, char := range s {
		alnum := ('a' <= char && char <= 'z') || ('0' <= char && char <= '9')
		if !alnum && (n == 0 || (char != '-' && char != '_' && char != '.')) {
			return false
		}
	}
	return true
}

func digest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
