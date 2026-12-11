package branchgavel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ImportNPM projects ordinary versioned dependencies from a saved npm
// packument. A nonempty selectedVersion limits the projection to one release.
func ImportNPM(reader io.Reader, selectedVersion string) (Catalog, error) {
	data, err := readBounded(reader)
	if err != nil {
		return Catalog{}, err
	}
	var packageData map[string]json.RawMessage
	if err := json.Unmarshal(data, &packageData); err != nil {
		return Catalog{}, err
	}
	var packageID string
	var versions map[string]json.RawMessage
	nameErr := json.Unmarshal(packageData["name"], &packageID)
	versionsErr := json.Unmarshal(packageData["versions"], &versions)
	if nameErr != nil || versionsErr != nil || !packageName(packageID) || len(versions) == 0 {
		return Catalog{}, errors.New("npm metadata requires an allowed package name and a versions map")
	}
	ids := sortedKeys(versions)
	if selectedVersion != "" {
		if _, found := versions[selectedVersion]; !found {
			return Catalog{}, fmt.Errorf("npm metadata does not contain %q", selectedVersion)
		}
		ids = []string{selectedVersion}
	}
	if len(ids) > 64 {
		return Catalog{}, errors.New("npm metadata has more than 64 releases, select one version")
	}
	pkg := Package{Name: packageID}
	for _, id := range ids {
		var record map[string]json.RawMessage
		if err := json.Unmarshal(versions[id], &record); err != nil {
			return Catalog{}, err
		}
		var name, version string
		if err := json.Unmarshal(record["name"], &name); err != nil || name != packageID {
			return Catalog{}, fmt.Errorf("npm release %q has a mismatched name", id)
		}
		if err := json.Unmarshal(record["version"], &version); err != nil || version != id {
			return Catalog{}, fmt.Errorf("npm release %q has an inconsistent version identity", id)
		}
		for _, key := range []string{
			"peerDependencies", "peerDependenciesMeta", "optionalDependencies", "acceptDependencies",
			"bundleDependencies", "bundledDependencies", "os", "cpu", "libc", "engines", "overrides",
		} {
			value := bytes.TrimSpace(record[key])
			if len(value) != 0 && !bytes.Equal(value, []byte("null")) &&
				len(bytes.TrimSpace(trimContainer(value))) != 0 {
				return Catalog{}, fmt.Errorf("npm release %s@%s uses unsupported %s", name, id, key)
			}
		}
		release := Release{Version: id}
		if raw := record["dependencies"]; len(raw) != 0 {
			var dependencies map[string]string
			if err := json.Unmarshal(raw, &dependencies); err != nil {
				return Catalog{}, fmt.Errorf("%s@%s: %w", name, id, err)
			}
			for _, target := range sortedKeys(dependencies) {
				release.Dependencies = append(release.Dependencies, Dependency{Package: target, Range: dependencies[target]})
			}
		}
		pkg.Releases = append(pkg.Releases, release)
	}
	return NormalizeCatalog(Catalog{Schema: 1, Packages: []Package{pkg}})
}

func trimContainer(value []byte) []byte {
	if len(value) > 1 && ((value[0] == '{' && value[len(value)-1] == '}') ||
		(value[0] == '[' && value[len(value)-1] == ']')) {
		return value[1 : len(value)-1]
	}
	return value
}

// Merge combines snapshots, rejecting overlapping release identities.
func Merge(catalogs ...Catalog) (Catalog, error) {
	combined := make(map[string][]Release)
	for _, c := range catalogs {
		if c.Schema != 1 {
			return Catalog{}, errors.New("catalog schema must be 1")
		}
		for _, pkg := range c.Packages {
			combined[pkg.Name] = append(combined[pkg.Name], pkg.Releases...)
		}
	}
	var catalog Catalog
	catalog.Schema = 1
	for _, name := range sortedKeys(combined) {
		catalog.Packages = append(catalog.Packages, Package{name, combined[name]})
	}
	return NormalizeCatalog(catalog)
}
