# Input and output formats

All documents use UTF-8 JSON. Catalogs, requests, saved npm metadata and locks are capped at 4 MiB. Result and plan readers accept up to 16 MiB. Native member names use lowercase ASCII and must match their schema. Object members cannot be repeated. CLI paths must name regular files. Pass `-` to read standard input instead. This release accepts schema 1.

## Catalog and request

A catalog contains `packages`, each with a `name` and a `releases` array. A release has a complete SemVer `version`, optional `dependencies`, and optional `features`. A request contains `roots`, an array of dependency objects.

~~~json
{
  "schema": 1,
  "packages": [
    {"name":"app","releases":[
      {"version":"1.3.0","features":{"insight":["metrics"],"metrics":[]},
       "dependencies":[{"package":"metrics-exporter","range":"^2.1.0","when":"metrics"}]}
    ]},
    {"name":"metrics-exporter","releases":[{"version":"2.1.2"}]}
  ]
}
~~~

A dependency requires `package` and `range`. Optional `features` requests features on the target. Optional `when` activates an edge when the source release has that named feature. Roots cannot have `when`. Requested features union across all active edges. Feature map values are arrays of features activated on the same release. All local implication and guard names must be declared by that release. Cycles terminate at the least feature closure. Features become active only by explicit requests and their implications. An unavailable transitive package or feature is a possible conflict rather than a malformed catalog.

Identifiers contain lowercase ASCII letters, digits, hyphens, underscores, and periods, with a letter or digit first and a 64-byte limit. Package names also allow `@scope/name`. A catalog has at most 512 packages, 64 releases per package, 8,192 releases in total, 32 features per release and 32,768 dependency and feature rule entries. The solver selects at most one version per package.

## Ranges

Versions follow SemVer 2.0 and have a 128-byte limit. Major, minor and patch fit unsigned 64-bit integers. Precedence handles prerelease identifiers numerically or lexically as defined by SemVer, and ignores build metadata.
[SemVer 2.0 specification](https://semver.org/spec/v2.0.0.html).

- `1.2.3` and `=1.2.3` match equivalent SemVer precedence. `>`, `>=`, `<` and `<=` compare precedence against a full version.
- `^1.2.3` accepts later releases of major 1. Below 1.0.0, caret keeps the fixed zero components through the first nonzero component. `^0.0.3` retains core 0.0.3.
- `~1.2.3` accepts later patches of 1.2. `*` accepts any stable release.
- Whitespace joins terms with AND. `||` joins up to eight alternatives. A prerelease only matches an alternative with a prerelease term on the same major/minor/patch tuple.
- Each alternative admits at most 16 terms. Full versions are required for endpoints. Partial versions, tags, hyphen intervals, aliases, tarball URLs, file paths and Git references are outside the grammar.

Candidate decisions prefer higher precedence. Tied releases differing by build metadata are ordered by their full identity in ascending ASCII order. Locks preserve that exact identity.

## Lock and upgrade

A lock has `schema`, `catalog_sha256`, `request_sha256` and `entries`. Entries have a package name, exact version and sorted active feature names. Fingerprints bind the document to canonical sorted metadata and the original root query. They attest to metadata identity rather than the content of any package archive. Lock validation follows active edges from the roots and compares the required closure with the supplied entries.

Upgrade takes a verified baseline catalog and lock, a new catalog, the original root query and one direct root target. The target must advance in SemVer precedence, even if an alternative build of the old release exists. Other locked versions are kept if still reachable unless the caller explicitly opts to permit changes. The returned lock is checked against the new catalog and original root request. A plan reports old and new entries for each changed package.

## Offline registry metadata

`import-npm` accepts a saved JSON [npm packument](https://github.com/npm/registry/blob/main/docs/responses/package-metadata.md). It projects ordinary versioned `dependencies` from the package's `versions` map into a Branchgavel catalog. `-version` selects an exact release and is required for packuments with more than 64 versions. Package and version identity must agree across the metadata record and enclosing map. Use `merge` to combine packages into a local catalog. An overlapping release identity fails the merge.

Versions with peer, optional, bundled, alternative, platform, engine or override constraints are rejected by this import. Descriptive metadata, release tags, development dependencies, distribution URLs and install-script information are outside the projection. The importer preserves version range text for this product's documented model. It never resolves npm placement, follows a URL, or downloads a package.
