package guardrail

import (
	"bytes"
	_ "embed"
	"fmt"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The rule data is Go-native YAML that mirrors the shapes of the old NeMo
// policy's regex_detection and injection_detection blocks, with the patterns
// ported to RE2. Keeping the rules as data (not code) is what lets the positive
// and negative sample corpora drive them without a rebuild.
//
//go:embed rules.default.yml
var defaultRulesYAML []byte

//go:embed secrets.default.yml
var defaultSecretsYAML []byte

// ruleSpec is one rule in a data file. It matches when every all_of pattern
// matches and at least one any_of pattern matches (a missing list is ignored);
// a rule with neither is rejected at load. A match found by any_of is ignored
// when one of the rule's allow patterns matches inside it, so a placeholder
// value cannot make the rule fire.
type ruleSpec struct {
	ID     string   `yaml:"id"`
	Reason string   `yaml:"reason,omitempty"`
	AllOf  []string `yaml:"all_of,omitempty"`
	AnyOf  []string `yaml:"any_of,omitempty"`
	Allow  []string `yaml:"allow,omitempty"`
}

// ruleFile mirrors the policy: rules per surface, and per-tool rules keyed by
// the canonical tool class (run_command, read_file, write_file). The top-level
// allow list applies to every rule in the file; "*" in a tool map is the
// fallback for a tool without its own entry, and an explicitly empty entry
// switches that tool off.
type ruleFile struct {
	Allow      []string              `yaml:"allow,omitempty"`
	Input      []ruleSpec            `yaml:"input,omitempty"`
	Output     []ruleSpec            `yaml:"output,omitempty"`
	ToolCall   map[string][]ruleSpec `yaml:"tool_call,omitempty"`
	ToolResult map[string][]ruleSpec `yaml:"tool_result,omitempty"`
}

// pattern is one compiled match pattern plus the literals one of which every
// match of it must contain. The literals are a cheap prefilter: most of the
// secrets rules are a vendor keyword surrounded by character classes, and a
// byte scan for the keyword is orders of magnitude cheaper than the regexp
// engine's NFA. An empty set means no literal could be proven required, so the
// pattern always runs.
type pattern struct {
	re   *regexp.Regexp
	lits []string // folded by foldText; matched against a foldText copy of the text
}

// rule is a compiled rule.
type rule struct {
	id     string
	reason string
	all    []pattern
	any    []pattern
	allow  []*regexp.Regexp
}

func (r rule) hasLiteral() bool {
	for _, p := range r.all {
		if len(p.lits) > 0 {
			return true
		}
	}
	for _, p := range r.any {
		if len(p.lits) > 0 {
			return true
		}
	}
	return false
}

// prefilter reports whether text can match the pattern as far as its literals
// tell. An empty set always passes.
func (p pattern) prefilter(lower string) bool {
	if len(p.lits) == 0 {
		return true
	}
	for _, lit := range p.lits {
		if strings.Contains(lower, lit) {
			return true
		}
	}
	return false
}

// match judges text. folded is text run through foldText, built once per
// Evaluate; a prefilter literal can only make a pattern run less often, never
// change its verdict, because it is extracted only when every match must carry
// one of the set.
func (r rule) match(text, folded string) bool {
	for _, p := range r.all {
		if !p.prefilter(folded) {
			return false
		}
		if !p.re.MatchString(text) {
			return false
		}
	}
	if len(r.any) == 0 {
		return len(r.all) > 0
	}
	for _, p := range r.any {
		if !p.prefilter(folded) {
			continue
		}
		if len(r.allow) == 0 {
			if p.re.MatchString(text) {
				return true
			}
			continue
		}
		for _, found := range p.re.FindAllString(text, -1) {
			if !allowed(r.allow, found) {
				return true
			}
		}
	}
	return false
}

// requiredLiterals reports a set of strings one of which every match of pattern
// must contain, folded to ASCII lowercase. It is conservative: a pattern whose
// tree does not prove any literal returns none, and the pattern then runs as
// before.
func requiredLiterals(expr string) []string {
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return nil
	}
	if branches(re) <= maxDistributedBranches {
		re = normalize(distribute(re))
	} else {
		re = normalize(re)
	}
	lits, ok := requiredStrings(re)
	if !ok {
		return nil
	}
	return uniqueLiterals(lits)
}

// maxDistributedBranches caps the tree that distribution is allowed to rebuild.
// The product of alternation arms is the worst case; past the cap the original
// (factored) tree is analysed, which is conservative.
const maxDistributedBranches = 64

// distribute rewrites a concat over an alternation back into an alternation of
// concats: A(?:B|C)D becomes (?:ABD|ACD). syntax.Parse factors common prefixes
// on its own, turning vendor keywords like fo1_|fm1|fm2_ into
// f(?:o1_|m1|m2_); the extracted literal then collapses to "f" and filters
// nothing. Distribution restores the full keywords for the analysis only —
// the compiled regexp is untouched.
func distribute(re *syntax.Regexp) *syntax.Regexp {
	for i, sub := range re.Sub {
		re.Sub[i] = distribute(sub)
	}
	if re.Op != syntax.OpConcat {
		return re
	}
	for i, sub := range re.Sub {
		if sub.Op != syntax.OpAlternate {
			continue
		}
		before := re.Sub[:i]
		after := re.Sub[i+1:]
		arms := make([]*syntax.Regexp, 0, len(sub.Sub))
		for _, arm := range sub.Sub {
			parts := make([]*syntax.Regexp, 0, len(before)+1+len(after))
			for _, node := range before {
				parts = append(parts, clone(node))
			}
			parts = append(parts, clone(arm))
			for _, node := range after {
				parts = append(parts, clone(node))
			}
			arms = append(arms, &syntax.Regexp{Op: syntax.OpConcat, Sub: parts})
		}
		return distribute(&syntax.Regexp{Op: syntax.OpAlternate, Sub: arms})
	}
	return re
}

// clone deep-copies a parse tree. Distribution reuses the prefix and suffix of
// one concat in every arm; normalizing those arms must not write through a
// shared node.
func clone(re *syntax.Regexp) *syntax.Regexp {
	if re == nil {
		return nil
	}
	out := &syntax.Regexp{
		Op:    re.Op,
		Flags: re.Flags,
		Rune:  append([]rune(nil), re.Rune...),
		Min:   re.Min,
		Max:   re.Max,
		Cap:   re.Cap,
		Name:  re.Name,
	}
	out.Sub = make([]*syntax.Regexp, len(re.Sub))
	for i, sub := range re.Sub {
		out.Sub[i] = clone(sub)
	}
	return out
}

// branches counts the arms distribution would produce.
func branches(re *syntax.Regexp) int {
	n := 1
	if re.Op == syntax.OpAlternate {
		n = len(re.Sub)
	}
	for _, sub := range re.Sub {
		n *= branches(sub)
		if n > maxDistributedBranches {
			return n
		}
	}
	return n
}

// normalize prepares the analysis tree: captures are transparent, adjacent
// literals are merged, and nested concatenations and alternations are flattened.
// Distribution leaves the prefix fragments of a factored pattern as separate
// nodes, so without this pass a branch like f+m+1 would still yield "f".
// It only shapes the tree literal extraction sees; the compiled regexp is
// untouched.
func normalize(re *syntax.Regexp) *syntax.Regexp {
	for i, sub := range re.Sub {
		re.Sub[i] = normalize(sub)
	}
	switch re.Op {
	case syntax.OpCapture:
		return re.Sub[0]
	case syntax.OpConcat:
		var flat []*syntax.Regexp
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpConcat {
				flat = append(flat, sub.Sub...)
				continue
			}
			flat = append(flat, sub)
		}
		merged := make([]*syntax.Regexp, 0, len(flat))
		for _, sub := range flat {
			if len(merged) > 0 && merged[len(merged)-1].Op == syntax.OpLiteral && sub.Op == syntax.OpLiteral {
				last := merged[len(merged)-1]
				last.Rune = append(append([]rune{}, last.Rune...), sub.Rune...)
				continue
			}
			merged = append(merged, sub)
		}
		re.Sub = merged
		if len(re.Sub) == 1 {
			return re.Sub[0]
		}
	case syntax.OpAlternate:
		var arms []*syntax.Regexp
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpAlternate {
				arms = append(arms, sub.Sub...)
				continue
			}
			arms = append(arms, sub)
		}
		re.Sub = arms
	}
	return re
}

func requiredStrings(re *syntax.Regexp) ([]string, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		lit, ok := literalString(re)
		if !ok {
			return nil, false
		}
		return []string{lit}, true
	case syntax.OpCapture, syntax.OpPlus:
		if len(re.Sub) > 0 {
			return requiredStrings(re.Sub[0])
		}
	case syntax.OpRepeat:
		// A repeat that permits zero occurrences requires nothing.
		if re.Min >= 1 && len(re.Sub) > 0 {
			return requiredStrings(re.Sub[0])
		}
	case syntax.OpConcat:
		// Every child of a concatenation must match, so any child's required
		// literals are required by the whole. Pick the child that filters best.
		var best []string
		for _, sub := range re.Sub {
			lits, ok := requiredStrings(sub)
			if !ok {
				continue
			}
			if best == nil || betterLiterals(lits, best) {
				best = lits
			}
		}
		return best, best != nil
	case syntax.OpAlternate:
		// A match takes one branch, and that branch needs one of its literals,
		// so the union of the branches' sets is required by the alternation.
		// Every branch must prove a set; a branch without one leaves no filter.
		var all []string
		for _, sub := range re.Sub {
			lits, ok := requiredStrings(sub)
			if !ok {
				return nil, false
			}
			all = append(all, lits...)
		}
		return all, len(all) > 0
	}
	return nil, false
}

// betterLiterals prefers the set whose shortest literal is longer, then the one
// with fewer literals: both make an accidental prefilter hit less likely.
func betterLiterals(a, b []string) bool {
	aShort, bShort := shortestLiteral(a), shortestLiteral(b)
	if aShort != bShort {
		return aShort > bShort
	}
	return len(a) < len(b)
}

func shortestLiteral(lits []string) int {
	shortest := len(lits[0])
	for _, lit := range lits[1:] {
		if len(lit) < shortest {
			shortest = len(lit)
		}
	}
	return shortest
}

func uniqueLiterals(lits []string) []string {
	seen := make(map[string]bool, len(lits))
	unique := make([]string, 0, len(lits))
	for _, lit := range lits {
		if lit == "" || seen[lit] {
			continue
		}
		seen[lit] = true
		unique = append(unique, lit)
	}
	return unique
}

// literalString renders a literal node as an ASCII-lowercased string. A literal
// outside ASCII gives up the prefilter rather than guess at Unicode folding.
func literalString(re *syntax.Regexp) (string, bool) {
	if len(re.Rune) == 0 {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(re.Rune))
	for _, r := range re.Rune {
		if r > 127 {
			return "", false
		}
		b.WriteByte(byte(r))
	}
	return foldText(b.String()), true
}

// foldText prepares text for the prefilter. It lowercases ASCII and maps the two
// non-ASCII runes Unicode simple case folding gives ASCII letters: U+017F LATIN
// SMALL LETTER LONG S (ſ) folds with s/S, and U+212A KELVIN SIGN (K) folds with
// k/K. Go's (?i) matches those, so a prefilter built from the folded literal
// would otherwise reject a real match. Every other rune is left as it is;
// literals that are not ASCII give up the prefilter instead.
func foldText(s string) string {
	folded := []byte(s)
	for i, c := range folded {
		if c >= 'A' && c <= 'Z' {
			folded[i] = c + 'a' - 'A'
		}
	}
	// Both byte sequences are complete UTF-8 encodings, so replacing them cannot
	// hit a continuation byte of another rune.
	if bytes.Contains(folded, longS) {
		folded = bytes.ReplaceAll(folded, longS, []byte("s"))
	}
	if bytes.Contains(folded, kelvin) {
		folded = bytes.ReplaceAll(folded, kelvin, []byte("k"))
	}
	return string(folded)
}

var (
	longS  = []byte("\u017f")
	kelvin = []byte("\u212a")
)

// allowed reports whether any allow pattern matches inside a finding.
func allowed(patterns []*regexp.Regexp, found string) bool {
	for _, re := range patterns {
		if re.MatchString(found) {
			return true
		}
	}
	return false
}

func compile(specs []ruleSpec, shared []*regexp.Regexp) ([]rule, error) {
	rules := make([]rule, 0, len(specs))
	for _, spec := range specs {
		if spec.ID == "" {
			return nil, fmt.Errorf("rule without an id")
		}
		if len(spec.AllOf) == 0 && len(spec.AnyOf) == 0 {
			return nil, fmt.Errorf("rule %q has no pattern", spec.ID)
		}
		compiled := rule{id: spec.ID, reason: spec.Reason, allow: shared}
		for _, pattern := range spec.Allow {
			re, err := regexp.Compile(pattern)
			if err != nil {
				return nil, fmt.Errorf("rule %q allow: %w", spec.ID, err)
			}
			compiled.allow = append(compiled.allow, re)
		}
		for _, expr := range spec.AnyOf {
			p, err := compilePattern(expr)
			if err != nil {
				return nil, fmt.Errorf("rule %q: %w", spec.ID, err)
			}
			compiled.any = append(compiled.any, p)
		}
		for _, expr := range spec.AllOf {
			p, err := compilePattern(expr)
			if err != nil {
				return nil, fmt.Errorf("rule %q: %w", spec.ID, err)
			}
			compiled.all = append(compiled.all, p)
		}
		rules = append(rules, compiled)
	}
	return rules, nil
}

func compileAllow(patterns []string, where string) ([]*regexp.Regexp, error) {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("%s allow: %w", where, err)
		}
		compiled = append(compiled, re)
	}
	return compiled, nil
}

// ruleEngine is a rule set built from a rule file. It serves the surfaces its
// data declares.
type ruleEngine struct {
	name       string
	surfaces   []string
	input      []rule
	output     []rule
	toolCall   map[string][]rule
	toolResult map[string][]rule
}

func (e *ruleEngine) Name() string { return e.name }

func (e *ruleEngine) Surfaces() []string { return e.surfaces }

// rulesInfo lists the engine's rules with their surface, in a stable order:
// input, output, then the tool rules by tool name. A rule disabled by config is
// still listed, with Enabled false.
func (e *ruleEngine) rulesInfo(disabled map[string]bool) []RuleInfo {
	rules := make([]RuleInfo, 0, len(e.input)+len(e.output))
	add := func(rs []rule, surface, tool string) {
		for _, r := range rs {
			rules = append(rules, RuleInfo{ID: r.id, Reason: r.reason, Surface: surface, Tool: tool, Enabled: !disabled[r.id]})
		}
	}
	add(e.input, SurfaceInput, "")
	add(e.output, SurfaceOutput, "")
	for _, tool := range sortedKeys(e.toolCall) {
		add(e.toolCall[tool], SurfaceToolCall, tool)
	}
	for _, tool := range sortedKeys(e.toolResult) {
		add(e.toolResult[tool], SurfaceToolResult, tool)
	}
	return rules
}

// sortedKeys returns a map's keys in ascending order, so a catalog built from a
// map is stable run to run.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (e *ruleEngine) Evaluate(in Input) (Verdict, bool) {
	var rules []rule
	switch in.Surface {
	case SurfaceInput:
		rules = e.input
	case SurfaceOutput:
		rules = e.output
	case SurfaceToolCall:
		set, ok := e.toolCall[in.Tool]
		if !ok {
			set = e.toolCall["*"]
		}
		rules = set
	case SurfaceToolResult:
		set, ok := e.toolResult[in.Tool]
		if !ok {
			set = e.toolResult["*"]
		}
		rules = set
	default:
		return Verdict{}, false
	}
	lower := ""
	for _, r := range rules {
		if r.hasLiteral() {
			lower = foldText(in.Text)
			break
		}
	}
	for _, r := range rules {
		if r.match(in.Text, lower) {
			return Verdict{RuleSet: e.name, Rule: r.id, Reason: r.reason}, true
		}
	}
	return Verdict{}, false
}

// compilePattern compiles one match pattern and extracts its required literal.
// A pattern whose parse fails is already rejected by regexp.Compile above, so a
// missing literal only costs the prefilter, never correctness.
func compilePattern(expr string) (pattern, error) {
	re, err := regexp.Compile(expr)
	if err != nil {
		return pattern{}, err
	}
	return pattern{re: re, lits: requiredLiterals(expr)}, nil
}

// loadRuleFile parses and compiles one embedded rule file.
func loadRuleFile(data []byte) (ruleFile, []rule, []rule, map[string][]rule, map[string][]rule, error) {
	var file ruleFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return file, nil, nil, nil, nil, err
	}
	shared, err := compileAllow(file.Allow, "file")
	if err != nil {
		return file, nil, nil, nil, nil, err
	}
	input, err := compile(file.Input, shared)
	if err != nil {
		return file, nil, nil, nil, nil, err
	}
	output, err := compile(file.Output, shared)
	if err != nil {
		return file, nil, nil, nil, nil, err
	}
	toolCall := map[string][]rule{}
	for tool, specs := range file.ToolCall {
		compiled, err := compile(specs, shared)
		if err != nil {
			return file, nil, nil, nil, nil, err
		}
		toolCall[tool] = compiled
	}
	toolResult := map[string][]rule{}
	for tool, specs := range file.ToolResult {
		compiled, err := compile(specs, shared)
		if err != nil {
			return file, nil, nil, nil, nil, err
		}
		toolResult[tool] = compiled
	}
	return file, input, output, toolCall, toolResult, nil
}
