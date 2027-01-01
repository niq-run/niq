package context

const (
	PreflightOutputReserve = 4096
	PreflightMinOutput     = 512
)

// Preflight judges whether a request fits the model window, whether compaction
// can still shrink it, and what output cap to use when only the reserve misses.
func Preflight(promptTokens, transcriptTokens, contextWindow, maxOutput int, budgetHard float64, tailTokens int) (over, shrinkable bool, outputCap int) {
	if contextWindow <= 0 {
		return false, false, 0
	}
	reserve := maxOutput
	if reserve <= 0 {
		reserve = PreflightOutputReserve
	}
	limit := int(float64(contextWindow) * budgetHard)
	if promptTokens+reserve <= limit {
		return false, false, 0
	}
	nonTranscript := promptTokens - transcriptTokens
	if nonTranscript < 0 {
		nonTranscript = 0
	}
	if promptTokens < limit && limit-promptTokens >= PreflightMinOutput {
		return false, false, limit - promptTokens
	}
	if nonTranscript+tailTokens+PreflightMinOutput > limit {
		return true, false, 0
	}
	return true, transcriptTokens > tailTokens, 0
}
