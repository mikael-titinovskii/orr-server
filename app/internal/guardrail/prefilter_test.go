package guardrail

import (
	"hash/fnv"
	"math/rand"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"
)

// A prefilter is only safe if every match of a pattern contains one of the
// literals extracted for it. This walks the shipped rule data, generates
// matching samples from each pattern's own parse tree, and checks the
// invariant. A wrong extraction would silently stop a rule from firing, which
// the fixed corpus alone cannot catch.
func TestPrefilterIsRequiredByEveryMatch(t *testing.T) {
	for _, data := range [][]byte{defaultRulesYAML, defaultSecretsYAML} {
		file, _, _, _, _, err := loadRuleFile(data)
		if err != nil {
			t.Fatalf("load rule file: %v", err)
		}
		specs := append([]ruleSpec{}, file.Input...)
		specs = append(specs, file.Output...)
		for _, set := range file.ToolCall {
			specs = append(specs, set...)
		}
		for _, set := range file.ToolResult {
			specs = append(specs, set...)
		}

		for _, spec := range specs {
			exprs := append(append([]string{}, spec.AllOf...), spec.AnyOf...)
			for _, expr := range exprs {
				lits := requiredLiterals(expr)
				if len(lits) == 0 {
					continue
				}
				re, err := regexp.Compile(expr)
				if err != nil {
					t.Fatalf("rule %s: compile %q: %v", spec.ID, expr, err)
				}
				parsed, err := syntax.Parse(expr, syntax.Perl)
				if err != nil {
					t.Fatalf("rule %s: parse %q: %v", spec.ID, expr, err)
				}
				rnd := rand.New(rand.NewSource(patternSeed(expr)))
				verified := 0
				for attempt := 0; attempt < 32; attempt++ {
					sample, ok := sampleMatch(parsed, rnd)
					if !ok || !re.MatchString(sample) {
						continue
					}
					verified++
					lower := foldText(sample)
					found := false
					for _, lit := range lits {
						if strings.Contains(lower, lit) {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("rule %s: prefilter %q misses a match of %q: %q", spec.ID, lits, expr, sample)
					}
				}
				if verified == 0 {
					t.Logf("rule %s: the generator produced no match for %q", spec.ID, expr)
				}
			}
		}
	}
}

func patternSeed(expr string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(expr))
	return int64(h.Sum64())
}

// sampleMatch builds one string from a parse tree. It is only a test aid: a
// pattern whose generated sample does not actually match is skipped, so a
// limitation here weakens coverage but cannot fail the test.
func sampleMatch(re *syntax.Regexp, rnd *rand.Rand) (string, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		return string(re.Rune), true
	case syntax.OpCharClass:
		if len(re.Rune) < 2 {
			return "", false
		}
		pair := rnd.Intn(len(re.Rune)/2) * 2
		return string(re.Rune[pair]), true
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return "x", true
	case syntax.OpConcat:
		var b strings.Builder
		for _, sub := range re.Sub {
			s, ok := sampleMatch(sub, rnd)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return "", false
		}
		return sampleMatch(re.Sub[rnd.Intn(len(re.Sub))], rnd)
	case syntax.OpStar, syntax.OpQuest:
		return "", true
	case syntax.OpPlus, syntax.OpCapture:
		if len(re.Sub) == 0 {
			return "", false
		}
		return sampleMatch(re.Sub[0], rnd)
	case syntax.OpRepeat:
		if len(re.Sub) == 0 {
			return "", false
		}
		var b strings.Builder
		for i := 0; i < re.Min; i++ {
			s, ok := sampleMatch(re.Sub[0], rnd)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return "", true
	}
	return "", false
}

// Go's (?i) folds two non-ASCII runes onto ASCII letters: U+017F onto s and
// U+212A onto k. A prefilter whose text copy only lowercased ASCII would skip a
// pattern that genuinely matches such text, so foldText must handle them.
func TestPrefilterSurvivesUnicodeSimpleFold(t *testing.T) {
	cases := []struct{ expr, sample string }{
		{`(?i)secret`, "ſecret"},
		{`(?i)key`, "Key"},
	}
	for _, tc := range cases {
		re := regexp.MustCompile(tc.expr)
		if !re.MatchString(tc.sample) {
			t.Fatalf("%q does not match %q", tc.expr, tc.sample)
		}
		lits := requiredLiterals(tc.expr)
		if len(lits) == 0 {
			t.Fatalf("%q: no prefilter extracted", tc.expr)
		}
		folded := foldText(tc.sample)
		found := false
		for _, lit := range lits {
			if strings.Contains(folded, lit) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%q: prefilter %q misses a fold match %q", tc.expr, lits, tc.sample)
		}
	}
}
