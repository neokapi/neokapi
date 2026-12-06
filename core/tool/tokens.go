package tool

import "unicode/utf8"

// EstimateTokens approximates the token count of a text as chars/4, rounded
// up, the chars-per-token rule of thumb. The AI providers expose no tokenizer,
// so a real count is not available without a call.
//
// It is the one pricing rule for pending work: `kapi up --plan`, the server's
// job estimate and the impact of a governance change all quote tokens through
// it, so the three figures share a basis.
func EstimateTokens(text string) int {
	chars := utf8.RuneCountInString(text)
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}
