// Package branchgavel resolves one version per package from an offline catalog.
package branchgavel

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// Version is a parsed Semantic Versioning 2.0 release identity.
type Version struct {
	raw  string
	core [3]uint64
	pre  []string
}

func (v Version) String() string { return v.raw }

// ParseVersion parses a complete version. Core components must fit uint64.
func ParseVersion(text string) (Version, error) {
	fail := func() (Version, error) { return Version{}, fmt.Errorf("invalid SemVer %q", text) }
	if len(text) == 0 || len(text) > 128 {
		return fail()
	}
	main, build, hasBuild := strings.Cut(text, "+")
	if hasBuild && !identifiers(build, false) {
		return fail()
	}
	core, prerelease, hasPrerelease := strings.Cut(main, "-")
	if hasPrerelease && !identifiers(prerelease, true) {
		return fail()
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return fail()
	}
	version := Version{raw: text}
	if hasPrerelease {
		version.pre = strings.Split(prerelease, ".")
	}
	for i, part := range parts {
		if !digits(part) || leadingZero(part) {
			return fail()
		}
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return fail()
		}
		version.core[i] = number
	}
	return version, nil
}

func identifiers(text string, prerelease bool) bool {
	for _, item := range strings.Split(text, ".") {
		if item == "" || (prerelease && digits(item) && leadingZero(item)) {
			return false
		}
		for _, char := range item {
			if !('0' <= char && char <= '9' || 'a' <= char && char <= 'z' ||
				'A' <= char && char <= 'Z' || char == '-') {
				return false
			}
		}
	}
	return true
}

func leadingZero(s string) bool { return len(s) > 1 && s[0] == '0' }

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, char := range s {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// Compare compares SemVer precedence. Build metadata does not affect it.
func (v Version) Compare(other Version) int {
	for i, component := range v.core {
		if result := cmp.Compare(component, other.core[i]); result != 0 {
			return result
		}
	}
	if len(v.pre) == 0 || len(other.pre) == 0 {
		switch {
		case len(v.pre) == len(other.pre):
			return 0
		case len(v.pre) == 0:
			return 1
		default:
			return -1
		}
	}
	for i := 0; i < min(len(v.pre), len(other.pre)); i++ {
		left, right := v.pre[i], other.pre[i]
		numericLeft, numericRight := digits(left), digits(right)
		switch {
		case numericLeft && !numericRight:
			return -1
		case numericRight && !numericLeft:
			return 1
		case numericLeft && numericRight && len(left) != len(right):
			return cmp.Compare(len(left), len(right))
		}
		if result := strings.Compare(left, right); result != 0 {
			return result
		}
	}
	return cmp.Compare(len(v.pre), len(other.pre))
}

type comparison struct {
	op      string
	version Version
}

// Range is a disjunction of nonempty comparator groups.
type Range struct {
	groups [][]comparison
}

// ParseRange parses exact versions, comparison, caret and tilde terms and "*"
// groups. Whitespace is conjunction and "||" separates alternatives.
func ParseRange(text string) (Range, error) {
	if text == "" || len(text) > 256 {
		return Range{}, fmt.Errorf("invalid range %q", text)
	}
	var result Range
	for _, arm := range strings.Split(text, "||") {
		fields := strings.Fields(arm)
		if len(fields) == 0 || len(fields) > 16 || len(result.groups) == 8 {
			return Range{}, fmt.Errorf("invalid or oversized range %q", text)
		}
		if len(fields) == 1 && fields[0] == "*" {
			result.groups = append(result.groups, nil)
			continue
		}
		group := make([]comparison, 0, len(fields))
		for _, field := range fields {
			operator := "="
			for _, possible := range []string{">=", "<=", ">", "<", "=", "^", "~"} {
				if strings.HasPrefix(field, possible) {
					operator = possible
					field = strings.TrimPrefix(field, possible)
					break
				}
			}
			version, err := ParseVersion(field)
			if err != nil {
				return Range{}, fmt.Errorf("range %q: %w", text, err)
			}
			group = append(group, comparison{operator, version})
		}
		result.groups = append(result.groups, group)
	}
	return result, nil
}

// Matches reports whether the release satisfies a range. A prerelease needs
// an explicitly mentioned prerelease of the same core in the matching arm.
func (r Range) Matches(version Version) bool {
	for _, group := range r.groups {
		possible := true
		prereleaseAllowed := len(version.pre) == 0
		for _, term := range group {
			prereleaseAllowed = prereleaseAllowed ||
				(len(term.version.pre) != 0 && term.version.core == version.core)
			if !term.matches(version) {
				possible = false
				break
			}
		}
		if possible && prereleaseAllowed {
			return true
		}
	}
	return false
}

func (t comparison) matches(v Version) bool {
	order := v.Compare(t.version)
	base := t.version.core
	switch t.op {
	case "=":
		return order == 0
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	case "~":
		return order >= 0 && v.core[0] == base[0] && v.core[1] == base[1]
	case "^":
		if order < 0 || v.core[0] != base[0] {
			return false
		}
		if base[0] != 0 {
			return true
		}
		return v.core[1] == base[1] && (base[1] != 0 || v.core[2] == base[2])
	}
	return false
}
