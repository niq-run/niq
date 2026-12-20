// Placeholder labels in the transcript: the echoed user message carries the
// exact reference sentence that was sent to the worker, but the transcript
// shows the same compact chip label the composer used instead of the raw
// sentence.
package tui

import (
	"regexp"
	"strings"
)

// refSentenceRe matches the skill/program sentence templates in both displayed
// languages (the same wording command.go inserts and experience.go produces),
// plus the worker mention placeholder (the same shape the WebUI sends). Group
// order mirrors the alternatives:
//
//	1 worker (zh skill), 2 skill name (zh), 3 skill name (en), 4 worker (en),
//	5 program name (zh), 6 program name (en), 7 worker id, 8 worker type.
var refSentenceRe = regexp.MustCompile(`请使用工作区 worker (.+?) 的「([^」]+)」技能。|Use the "([^"]+)" skill from workspace worker (.+?)\.|请使用「([^」]+)」程序。|Use the "([^"]+)" program\.|\[worker id=([^;\]]+); type=([^\]]+)\]`)

var workerIDParenRe = regexp.MustCompile(`\s+\([^()]*\)$`)

// chipWorkerName strips a sentence's " (worker-id)" suffix when the worker has
// a display label, so the transcript chip matches the composer chip's label.
func chipWorkerName(worker string) string {
	if label := strings.TrimSpace(workerIDParenRe.ReplaceAllString(worker, "")); label != "" {
		return label
	}
	return worker
}

// referenceChipLabel turns one matched sentence into its compact bracket label.
func referenceChipLabel(m []string) string {
	switch {
	case m[2] != "":
		return "[skill " + m[2] + " · " + chipWorkerName(m[1]) + "]"
	case m[3] != "":
		return "[skill " + m[3] + " · " + chipWorkerName(m[4]) + "]"
	case m[5] != "":
		return "[program " + m[5] + "]"
	case m[6] != "":
		return "[program " + m[6] + "]"
	case m[7] != "":
		return "[worker " + strings.TrimSpace(m[7]) + "]"
	}
	return ""
}

// replaceReferenceSentences swaps every reference sentence in text for its chip
// label, leaving any surrounding prose untouched.
func replaceReferenceSentences(text string) string {
	idx := refSentenceRe.FindAllStringSubmatchIndex(text, -1)
	if len(idx) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, at := range idx {
		b.WriteString(text[last:at[0]])
		m := refSentenceRe.FindStringSubmatch(text[at[0]:at[1]])
		b.WriteString(referenceChipLabel(m))
		last = at[1]
	}
	b.WriteString(text[last:])
	return b.String()
}
