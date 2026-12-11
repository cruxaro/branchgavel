# Technical interview notes

Branchgavel resolves version assignments against a finite offline catalog. Its core algorithm builds Boolean constraints and searches them directly. It retains independently checkable evidence for a failed request.

- A dependency is an implication from the selected source release, and if needed its active feature, to a disjunction of acceptable target releases. Requested features also have explicit activation implications.
- The prefix encoding gives an at-most-one rule with a linear number of clauses per package. Marked presence arises from roots and reachable requirements.
- An assignment trail records whether each literal is a decision or an implication. Resolution follows conflicting antecedents until the learned clause has one highest-level literal. The solver can assert that literal after a nonchronological jump.
- The proof checker regenerates source clauses and verifies complementary pivots. The lock validator separately walks a successful concrete dependency graph and rejects extraneous packages or features.
- Review found that a reflexive edge could give a ground clause both signs of a pivot. The formula now omits tautologies, and derivation and replay require exactly one opposite pivot sign in each parent. A regression exercises both the rejected proof step and a valid self-dependent package.
- The independent oracle enumerates concrete assignments for small catalogs, including absent packages. It then checks a separate concrete reachability closure. A backjump fixture forces alternative branches and skips an unrelated decision level.
- A saved npm metadata projection rejects fields its model cannot preserve. npm's nested placement and peer dependency rules are outside the supported model.
- Large catalogs would benefit from indexed watched literals, problem decomposition and stronger proof compaction. Hard input and search limits preserve predictable failure statuses for the supported size.
