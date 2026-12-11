package branchgavel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

func (p Proof) sources(f *formula) []ProofSource {
	count := len(f.facts)
	seen := make(map[int]bool)
	queue := []int{p.Root}
	var leaves []int
	for len(queue) != 0 {
		last := len(queue) - 1
		id := queue[last]
		queue = queue[:last]
		if seen[id] {
			continue
		}
		seen[id] = true
		if id <= count {
			leaves = append(leaves, id)
			continue
		}
		step := p.Steps[id-count-1]
		queue = append(queue, step.Left, step.Right)
	}
	slices.Sort(leaves)
	result := make([]ProofSource, 0, len(leaves))
	for _, id := range leaves {
		result = append(result, ProofSource{id, f.facts[id-1].origin})
	}
	return result
}

// VerifyProof rebuilds the exact input rules and replays the certificate.
func VerifyProof(ctx context.Context, catalog Catalog, request Request, proof Proof) error {
	input, err := prepare(catalog, request)
	if err != nil {
		return err
	}
	return verifyProof(ctx, compile(input, restrictions{}), proof)
}

// VerifyUpgradeProof verifies a failed plan under its baseline and pin policy.
func VerifyUpgradeProof(ctx context.Context, baseline, current Catalog, request Request, lock Lock, policy UpgradeRequest, proof Proof) error {
	input, rules, err := prepareUpgrade(baseline, current, request, lock, policy)
	if err != nil {
		return err
	}
	return verifyProof(ctx, compile(input, rules), proof)
}

func verifyProof(ctx context.Context, f *formula, proof Proof) error {
	if len(proof.Steps) > 32_768 || proof.Root <= 0 || proof.Root != len(f.facts)+len(proof.Steps) {
		// A proof may directly reference an empty ground clause even if later
		// ground clauses exist. Every generated derived proof ends at its root.
		if !(len(proof.Steps) == 0 && proof.Root > 0 && proof.Root <= len(f.facts) &&
			len(f.facts[proof.Root-1].clause) == 0) {
			return errors.New("invalid proof root or step count")
		}
	}
	clauses := make([][]int, 1, len(f.facts)+len(proof.Steps)+1)
	for _, base := range f.facts {
		clauses = append(clauses, base.clause)
	}
	literals := 0
	for i, step := range proof.Steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if step.Left <= 0 || step.Left >= len(clauses) || step.Right <= 0 || step.Right >= len(clauses) ||
			step.Pivot <= 0 || step.Pivot > f.vars {
			return fmt.Errorf("invalid ancestry or pivot at proof step %d", i+1)
		}
		resolvent, err := checkedResolution(clauses[step.Left], clauses[step.Right], step.Pivot)
		if err != nil {
			return fmt.Errorf("proof step %d: %w", i+1, err)
		}
		literals += len(resolvent)
		if literals > 1_000_000 {
			return errors.New("proof exceeds replay memory bound")
		}
		clauses = append(clauses, resolvent)
	}
	if len(clauses[proof.Root]) != 0 {
		return errors.New("proof root is not a contradiction")
	}
	if !reflect.DeepEqual(proof.sources(f), proof.Sources) {
		return errors.New("proof explanation sources differ from the declared rules")
	}
	return nil
}

// The verifier uses literal membership rather than the solver's sorted-vector
// resolver and checks the complementary pivot explicitly.
func checkedResolution(left, right []int, pivot int) ([]int, error) {
	leftSigns, rightSigns := 0, 0
	values := make(map[int]bool)
	for side, clause := range [][]int{left, right} {
		for _, literal := range clause {
			if literal == pivot || literal == -pivot {
				if side == 0 {
					if leftSigns != 0 && leftSigns != literal {
						return nil, errors.New("two pivot polarities in the left antecedent")
					}
					leftSigns = literal
				} else {
					if rightSigns != 0 && rightSigns != literal {
						return nil, errors.New("two pivot polarities in the right antecedent")
					}
					rightSigns = literal
				}
				continue
			}
			if values[-literal] {
				return nil, errors.New("tautological resolvent")
			}
			values[literal] = true
		}
	}
	if leftSigns == 0 || leftSigns != -rightSigns {
		return nil, errors.New("clauses do not contain complementary pivot literals")
	}
	result := make([]int, 0, len(values))
	for t := range values {
		result = append(result, t)
	}
	slices.Sort(result)
	return result, nil
}
