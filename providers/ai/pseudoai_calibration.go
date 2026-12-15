package aiprovider

import "time"

// The pseudo-ai latency model: a call takes a time to first token, plus its
// output tokens divided by a token rate, each drawn from a lognormal
// distribution.
//
// Calibrated 2026-12-15 from the production gen_ai.call spans in Sentry for
// the platform's OpenAI model (gpt-6.1-terra), successful calls from
// 2026-11-15 to 2026-12-12:
//
//	operation                    calls   p50      p75      p95      p99
//	openai translate (1 block)     209   3.34 s   5.19 s   9.38 s   12.7 s
//	openai chat_structured      11 650  23.2 s   35.4 s   50.6 s   60.4 s
//	(batch translation)
//
// The spans carry no token counts in Sentry (gen_ai.usage.* is not indexed),
// so the fit takes the output size of each operation from the translate tool's
// budgets instead: about 60 tokens for one block, about 1,200 for a batch. The
// four parameters were fitted by simulation to the p50 and p95 of both rows.
// The model then gives:
//
//	output tokens   p50      p75      p95      p99
//	   60           3.39 s   4.99 s   9.39 s   15.3 s
//	1,200          23.1 s   31.4 s   49.1 s   68.1 s
//
// Recalibrate once the spans carry their token counts, per output-token band.
const (
	pseudoTTFTMedian      = 2200 * time.Millisecond
	pseudoTTFTSigma       = 0.8
	pseudoTokenRateMedian = 60.0 // output tokens per second
	pseudoTokenRateSigma  = 0.5
)
