package tool

import "unicode/utf8"

// EstimateTokens approximates the token count of a text as chars/4, rounded
// up, the chars-per-token rule of thumb. The AI providers expose no tokenizer,
// so a real count is not available without a call.
//
// It counts the text alone. What the AI requests that draft texts take, with
// their instructions and the translations, is aitools.RequestTokens.
func EstimateTokens(text string) int {
	chars := utf8.RuneCountInString(text)
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}

// RoundEstimate rounds an estimate to two significant digits, for a surface that
// shows it. More digits suggest a precise count.
func RoundEstimate[N int | int64](n N) N {
	unit := N(1)
	for n/unit >= 100 {
		unit *= 10
	}
	return (n + unit/2) / unit * unit
}
