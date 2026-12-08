package app

import (
	"strconv"
	"strings"
)

// The four things a guard check can decide about a request: it blocked a
// request the engine rejected, it observed a verdict on a delivered answer, it
// could not answer, or an allow window waived it.
const (
	guardOutcomeBlocked     = "blk"
	guardOutcomeObserved    = "obs"
	guardOutcomeUnavailable = "n/a"
	guardOutcomeSkipped     = "skip"
)

// logGuardOutcome returns the outcome word for record's guardrail event, or
// blank when the guardrails judged nothing worth reporting.
func logGuardOutcome(record requestRecord) string {
	switch {
	case record.GuardBlocked:
		return guardOutcomeBlocked
	case record.GuardSkipped:
		return guardOutcomeSkipped
	case record.GuardUnavailable:
		return guardOutcomeUnavailable
	case record.GuardObserved:
		return guardOutcomeObserved
	}
	return ""
}

// guardPhaseShort keeps the check direction readable in a narrow column.
func guardPhaseShort(phase string) string {
	switch phase {
	case "input":
		return "in"
	case "tool_result":
		return "tool"
	case "output":
		return "out"
	}
	return phase
}

// guardRailShort names the rail that decided the check rather than repeating the
// words every rail shares. "hf classifier check input" and "regex check input"
// both read the request, so the cell keeps the rail an operator would go and
// edit, prefixed by the surface it read.
func guardRailShort(rail string) string {
	rail = strings.TrimSpace(rail)
	switch rail {
	case "", guardRailUnavailable, guardRailSkipped:
		return ""
	case "injection detection":
		return "inject"
	case guardrailLinkageRail:
		return "unlinked"
	}
	if name, tail, ok := strings.Cut(rail, " check "); ok {
		switch tail {
		case "tool call":
			return "call"
		case "tool result":
			return "result"
		}
		if name == "hf classifier" {
			return "hf"
		}
		return name
	}
	return rail
}

// guardScoreText keeps the classifier's own confidence, which is the difference
// between an obvious false positive and a real hit. The label is "MALICIOUS
// 0.973"; the column already says which rail decided, so only the number stays.
func guardScoreText(label string) string {
	fields := strings.Fields(label)
	if len(fields) < 2 {
		return ""
	}
	score, err := strconv.ParseFloat(fields[len(fields)-1], 64)
	if err != nil || score <= 0 || score > 1 {
		return ""
	}
	return strings.TrimPrefix(strconv.FormatFloat(score, 'f', 2, 64), "0")
}

// logGuardCell renders the Guard column: what the check decided, which rail and
// direction decided it, and how sure the classifier was when it had a score.
func logGuardCell(record requestRecord) string {
	outcome := logGuardOutcome(record)
	if outcome == "" {
		return ""
	}
	parts := []string{outcome}
	rail, phase := guardRailShort(record.GuardRail), guardPhaseShort(record.GuardPhase)
	switch {
	case rail != "" && phase != "":
		parts = append(parts, phase+":"+rail)
	case rail != "":
		parts = append(parts, rail)
	case phase != "":
		parts = append(parts, phase)
	}
	if score := guardScoreText(record.GuardLabel); score != "" {
		parts = append(parts, score)
	}
	return strings.Join(parts, " ")
}
