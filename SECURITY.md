# Security and trust

Branchgavel reads data files and emits results. It makes no network calls, executes no package code, and never opens paths learned from package metadata. A registry projection copies versioned dependency data to a local catalog. Its proof is relative to that input. The metadata fingerprints bind a lock to a catalog and request and do not verify software artifacts or registry authenticity.

The JSON decoder limits byte size and nesting. Catalog validation bounds versions, features and dependency counts. Conflict search limits work, duration and proof retention. Interrupted and budget-limited searches have an indeterminate result. Lock verification rejects incomplete closures and unrequested entries.

Package names and versions are intended for structural identification. Treat data and reports from private registries as potentially confidential.
