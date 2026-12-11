package branchgavel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// Status separates proven failure from resource exhaustion.
type Status string

const (
	Resolved      Status = "resolved"
	Unsatisfiable Status = "unsatisfiable"
	Indeterminate Status = "indeterminate"
)

// Limits sets work, proof and wall-clock limits for one solving operation.
type Limits struct {
	Work       int
	ProofSteps int
	Timeout    time.Duration
}

func DefaultLimits() Limits {
	return Limits{Work: 2_000_000, ProofSteps: 16_384, Timeout: 3 * time.Second}
}

func (l Limits) normalized() (Limits, error) {
	d := DefaultLimits()
	if l.Work == 0 {
		l.Work = d.Work
	}
	if l.ProofSteps == 0 {
		l.ProofSteps = d.ProofSteps
	}
	if l.Timeout == 0 {
		l.Timeout = d.Timeout
	}
	if l.Work < 1 || l.Work > 20_000_000 || l.ProofSteps < 1 || l.ProofSteps > 32_768 ||
		l.Timeout < 0 || l.Timeout > time.Minute {
		return Limits{}, errors.New("solver limits out of range")
	}
	return l, nil
}

// Stats records work over Boolean assignments and sound resolution steps.
type Stats struct {
	Variables   int `json:"variables"`
	GroundRules int `json:"ground_rules"`
	Decisions   int `json:"decisions"`
	Propagated  int `json:"propagated"`
	Conflicts   int `json:"conflicts"`
	Learned     int `json:"learned"`
	Backjumps   int `json:"backjumps"`
	LargestJump int `json:"largest_jump"`
	Work        int `json:"work"`
}

// ResolutionStep derives a clause by eliminating Pivot from two earlier clauses.
type ResolutionStep struct {
	Left  int `json:"left"`
	Right int `json:"right"`
	Pivot int `json:"pivot"`
}

// Proof is a topological resolution certificate. Ground clause IDs start at 1.
type Proof struct {
	Root    int              `json:"root"`
	Steps   []ResolutionStep `json:"steps"`
	Sources []ProofSource    `json:"sources"`
}

// ProofSource describes one actual declared rule used by a proof.
type ProofSource struct {
	Clause int    `json:"clause"`
	Origin Origin `json:"origin"`
}

// Result is the versioned resolution response.
type Result struct {
	Schema int    `json:"schema"`
	Status Status `json:"status"`
	Reason string `json:"reason,omitempty"`
	Lock   *Lock  `json:"lock,omitempty"`
	Proof  *Proof `json:"proof,omitempty"`
	Stats  Stats  `json:"stats"`
}

func DecodeResult(reader io.Reader) (Result, error) {
	var result Result
	err := decodeSized(reader, &result, 16<<20)
	return result, err
}

// Resolve chooses versions for the given roots and independently checks its result.
func Resolve(ctx context.Context, catalog Catalog, request Request, limits Limits) (Result, error) {
	input, err := prepare(catalog, request)
	if err != nil {
		return Result{}, err
	}
	return resolve(ctx, input, restrictions{}, limits)
}

func resolve(ctx context.Context, input *indexed, policy restrictions, limits Limits) (Result, error) {
	limits, err := limits.normalized()
	if err != nil {
		return Result{}, err
	}
	form := compile(input, policy)
	s := newSolver(ctx, form, limits, policy.upgrade)
	outcome, proofID, err := s.run()
	if err != nil {
		return Result{}, err
	}
	result := Result{Schema: 1, Status: outcome, Reason: s.stop, Stats: s.stats}
	switch outcome {
	case Resolved:
		lock, err := buildLock(input, s)
		if err != nil {
			return Result{}, err
		}
		if err := validate(input, *lock); err != nil {
			return Result{}, fmt.Errorf("generated lock failed independent validation: %w", err)
		}
		result.Lock = lock
	case Unsatisfiable:
		proof := Proof{Root: proofID, Steps: s.steps}
		proof.Sources = proof.sources(form)
		if err := verifyProof(ctx, form, proof); err != nil {
			if ctx.Err() != nil {
				result.Status, result.Reason = Indeterminate, "canceled"
				return result, nil
			}
			return Result{}, fmt.Errorf("generated proof failed independent validation: %w", err)
		}
		result.Proof = &proof
	}
	return result, nil
}

type solver struct {
	ctx         context.Context
	end         time.Time
	limits      Limits
	form        *formula
	priority    string
	stats       Stats
	stop        string
	clause      [][]int
	occurrences [][]int
	steps       []ResolutionStep
	watched     map[int]bool
	proofLits   int
	value       []int8
	level       []int
	reason      []int
	trail       []int
	marks       []int
	head        int
}

func newSolver(ctx context.Context, form *formula, limits Limits, priority string) *solver {
	n := form.vars + 1
	s := &solver{
		ctx: ctx, end: time.Now().Add(limits.Timeout), limits: limits, form: form, priority: priority,
		stats:  Stats{Variables: form.vars, GroundRules: len(form.facts)},
		clause: make([][]int, 1, len(form.facts)+1), occurrences: make([][]int, n*2),
		watched: make(map[int]bool),
		value:   make([]int8, n), level: make([]int, n), reason: make([]int, n),
	}
	for _, fact := range form.facts {
		id := len(s.clause)
		s.clause = append(s.clause, fact.clause)
		s.watch(id)
	}
	return s
}

func absolute(lit int) int {
	if lit < 0 {
		return -lit
	}
	return lit
}

func occurrence(lit int) int {
	if lit < 0 {
		return -2*lit + 1
	}
	return 2 * lit
}

func (s *solver) watch(id int) {
	for _, lit := range s.clause[id] {
		i := occurrence(lit)
		s.occurrences[i] = append(s.occurrences[i], id)
	}
}

func (s *solver) work() bool {
	switch {
	case s.ctx.Err() != nil:
		s.stop = "canceled"
	case !time.Now().Before(s.end):
		s.stop = "time_budget"
	case s.stats.Work >= s.limits.Work:
		s.stop = "work_budget"
	default:
		s.stats.Work++
		return true
	}
	return false
}

func (s *solver) eval(lit int) int8 {
	value := s.value[absolute(lit)]
	if lit < 0 {
		return -value
	}
	return value
}

func (s *solver) assign(lit, id int) {
	v := absolute(lit)
	s.value[v] = 1
	if lit < 0 {
		s.value[v] = -1
	}
	s.level[v] = len(s.marks)
	s.reason[v] = id
	s.trail = append(s.trail, lit)
	if id != 0 {
		s.stats.Propagated++
	}
}

func (s *solver) initialize() int {
	for i, fact := range s.form.facts {
		if !s.work() {
			return 0
		}
		if len(fact.clause) == 0 {
			return i + 1
		}
		if len(fact.clause) != 1 {
			continue
		}
		lit := fact.clause[0]
		switch s.eval(lit) {
		case 0:
			s.assign(lit, i+1)
		case -1:
			return i + 1
		}
	}
	return 0
}

func (s *solver) propagate() int {
	for s.head < len(s.trail) {
		falseLit := -s.trail[s.head]
		s.head++
		for _, id := range s.occurrences[occurrence(falseLit)] {
			if !s.work() {
				return 0
			}
			var open int
			satisfied := false
			for _, lit := range s.clause[id] {
				if !s.work() {
					return 0
				}
				switch s.eval(lit) {
				case 1:
					satisfied = true
				case 0:
					if open != 0 {
						satisfied = true // Still at least two unassigned literals.
					}
					open = lit
				}
				if satisfied {
					break
				}
			}
			if satisfied {
				continue
			}
			if open == 0 {
				return id
			}
			s.assign(open, id)
		}
	}
	return 0
}

func (s *solver) decide() int {
	var best int
	bestCount := int(^uint(0) >> 1)
	priority := false
	for _, d := range s.form.demands {
		if !s.work() {
			return 0
		}
		active := true
		for _, guard := range d.guards {
			if s.eval(guard) != 1 {
				active = false
				break
			}
		}
		if !active {
			continue
		}
		var count, first int
		satisfied := false
		for _, alternative := range d.options {
			if !s.work() {
				return 0
			}
			switch s.eval(alternative) {
			case 1:
				satisfied = true
			case 0:
				if first == 0 {
					first = alternative
				}
				count++
			}
			if satisfied {
				break
			}
		}
		if satisfied {
			continue
		}
		choosePriority := d.pkg == s.priority
		if first != 0 && ((choosePriority && !priority) || (choosePriority == priority && count < bestCount)) {
			best, bestCount, priority = first, count, choosePriority
		}
	}
	return best
}

func (s *solver) run() (Status, int, error) {
	conflict := s.initialize()
	for s.stop == "" {
		if conflict == 0 {
			conflict = s.propagate()
		}
		if s.stop != "" {
			break
		}
		if conflict != 0 {
			s.stats.Conflicts++
			learned, back, unit, err := s.analyze(conflict)
			if err != nil {
				return "", 0, err
			}
			if s.stop != "" {
				break
			}
			if unit == 0 {
				return Unsatisfiable, learned, nil
			}
			s.stats.Learned++
			distance := len(s.marks) - back
			s.stats.LargestJump = max(s.stats.LargestJump, distance)
			if distance > 1 {
				s.stats.Backjumps++
			}
			s.unwind(back)
			if learned > len(s.form.facts) && !s.watched[learned] {
				s.watch(learned)
				s.watched[learned] = true
			}
			s.assign(unit, learned)
			conflict = 0
			continue
		}
		decision := s.decide()
		if s.stop != "" {
			break
		}
		if decision == 0 {
			// Unspecified variables can be false. Check every clause under
			// that completion before publishing a result.
			for _, fact := range s.form.facts {
				valid := false
				if !s.work() {
					return Indeterminate, 0, nil
				}
				for _, lit := range fact.clause {
					value := s.eval(lit)
					if value > 0 || (value == 0 && lit < 0) {
						valid = true
						break
					}
				}
				if !valid {
					return "", 0, errors.New("solver reached a non-solution")
				}
			}
			return Resolved, 0, nil
		}
		s.stats.Decisions++
		s.marks = append(s.marks, len(s.trail))
		s.assign(decision, 0)
	}
	return Indeterminate, 0, nil
}

func (s *solver) unwind(back int) {
	cut := s.marks[back]
	for _, lit := range s.trail[cut:] {
		v := absolute(lit)
		s.value[v], s.level[v], s.reason[v] = 0, 0, 0
	}
	s.trail = s.trail[:cut]
	s.head = min(s.head, cut)
	s.marks = s.marks[:back]
}

func (s *solver) analyze(id int) (learned, back, unit int, err error) {
	for {
		clause := s.clause[id]
		if len(clause) == 0 {
			return id, 0, 0, nil
		}
		if !s.work() {
			return 0, 0, 0, nil
		}
		top, count, below, lead := 0, 0, 0, 0
		for _, lit := range clause {
			level := s.level[absolute(lit)]
			switch {
			case level > top:
				below, top, count, lead = top, level, 1, lit
			case level == top:
				count++
				lead = lit
			case level > below:
				below = level
			}
		}
		if top > 0 && count == 1 {
			return id, below, lead, nil
		}
		var pivot, reason int
		for i := len(s.trail) - 1; i >= 0; i-- {
			lit := s.trail[i]
			variable := absolute(lit)
			_, present := slices.BinarySearch(clause, -lit)
			if present && s.level[variable] == top && s.reason[variable] != 0 {
				pivot, reason = variable, s.reason[variable]
				break
			}
		}
		if reason == 0 {
			return 0, 0, 0, errors.New("conflict has no resolvable reason")
		}
		next, err := resolveClauses(clause, s.clause[reason], pivot)
		if err != nil {
			return 0, 0, 0, err
		}
		if len(s.steps) == s.limits.ProofSteps || s.proofLits+len(next) > 1_000_000 {
			s.stop = "proof_budget"
			return 0, 0, 0, nil
		}
		s.steps = append(s.steps, ResolutionStep{id, reason, pivot})
		s.proofLits += len(next)
		id = len(s.clause)
		s.clause = append(s.clause, next)
	}
}

func resolveClauses(a, b []int, pivot int) ([]int, error) {
	_, aPositive := slices.BinarySearch(a, pivot)
	_, aNegative := slices.BinarySearch(a, -pivot)
	_, bPositive := slices.BinarySearch(b, pivot)
	_, bNegative := slices.BinarySearch(b, -pivot)
	if aPositive == aNegative || bPositive == bNegative || aPositive == bPositive {
		return nil, errors.New("resolution requires exactly one complementary pivot per antecedent")
	}
	combined := make([]int, 0, len(a)+len(b))
	for _, clause := range [][]int{a, b} {
		for _, literal := range clause {
			if absolute(literal) != pivot {
				combined = append(combined, literal)
			}
		}
	}
	slices.Sort(combined)
	combined = slices.Compact(combined)
	for _, literal := range combined {
		if _, opposite := slices.BinarySearch(combined, -literal); opposite {
			return nil, errors.New("tautological learned clause")
		}
	}
	return combined, nil
}
