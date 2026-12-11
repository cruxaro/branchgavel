# Solver design

## Finite package universe

The input is one offline catalog of available releases. Each package has a finite version domain, and absent packages remain possible until a root or active dependency demands them. Features form a directed implication graph inside an available release. Installing compatible roots means choosing one version per demanded package and activating the least feature closure.

Refbound checks whether existing API usage is compatible with a known version. Branchgavel chooses a coherent transitive version assignment before such code is built.

## Boolean encoding and search

Each release and package feature has a Boolean variable. A root contributes a disjunction of matching release variables. A dependency guards its matching release disjunction with the negation of the parent release and, for an optional edge, the negation of the source feature. Further implications activate requested and implied features. A release satisfying a request must declare all requested features. Feature flags only activate after a valid request or implication. A linear prefix encoding limits each package to one release without a quadratic pairwise constraint set.

Unit propagation watches the literal occurrences made false by each new assignment. If every other term in a clause is false, the remaining term is forced and retains the originating clause. Decisions consider active unresolved demands, giving priority to smaller remaining choices and then to higher versions. The solver fixes one direct root first during an upgrade. It checks the complete Boolean model before interpreting a solution. A separate concrete graph traversal verifies the package and feature closure.

When a clause becomes false, the solver follows antecedents on the assignment trail. Each resolution step cancels one complementary pivot. The learned clause retains the facts blocking the current attempt and leaves one highest-level term, so it can make progress after jumping back to the second-highest level. An empty clause proves a conflict for the whole query. The verifier reconstructs the deterministic ground rules, independently checks each pivot and resolution step, and verifies that the displayed source rules are actual proof leaves.
[PubGrub solver design](https://dart.googlesource.com/pub.git/%2Bshow/4edf5cb2/doc/solver.md), [OPIUM's package constraints](https://cseweb.ucsd.edu/~lerner/papers/opium.html).

Our formula, search implementation, and proof checker are original. PubGrub uses version-set incompatibilities. Branchgavel instead encodes the finite offline universe and derives Boolean resolution certificates.

## Resource model

Catalog limits bound variables and clauses. Search limits cap work, proof retention and elapsed time. Work counts examined ground rules, affected clauses and their literals, candidate scans, and conflict-resolution steps. Proof retention has an additional bound of one million derived literals. Normalization, formula construction, and proof and lock validation use their own finite input bounds. A limit yields indeterminate. Only a validated empty-clause proof yields an unsatisfiable result.

The problem is exponential in the worst case. Partial propagation cannot prove that a version outside the examined branches is compatible or incompatible. The test oracle enumerates concrete assignments independently, including absent packages, and computes reachability and features for each candidate to check the solver. A separate fixture checks that conflict learning skips an unrelated decision level.

## Semantics and exclusions

The result depends on the snapshot and root request. Versions have SemVer precedence, with explicit project-specific rules for ranges and prerelease admission. Features are monotone and coalesce in one selected release per package. Cargo also unifies some features, but its version placement and feature rules differ.
[Cargo feature unification](https://doc.rust-lang.org/cargo/reference/features.html).
