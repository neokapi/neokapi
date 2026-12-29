//go:build e2e && onnx

package e2e

// partOfSpeechSentences are texts with a word that can be more than one part of speech.
// The part of speech is the one a person gives the word in that text. The sentences
// come from the documentation of this repository, or were written for this test.
//
// acceptedErrors in the test has the texts that the model gets wrong today. A new model
// or a change of the rule may shorten that list. A text that joins it makes the test
// fail, so a person looks at it.
var partOfSpeechSentences = []struct{ word, partOfSpeech, text string }{
	{"leverage", "noun", "This gives us leverage in the talks."},
	{"leverage", "noun", "The flow does the same work in every case (leverage, translate, check)."},
	{"leverage", "noun", "A typical translation flow with content-memory leverage, AI translation for new blocks, and quality checks."},
	{"leverage", "noun", "The file contains the source and output pairs, leverage counts and the format version."},
	{"leverage", "noun", "One overlay type is excluded: the content-memory leverage marker."},
	{"leverage", "verb", "We leverage the cache to save time."},
	{"leverage", "verb", "Leverage your existing translations."},
	{"leverage", "verb", "They leveraged the data of last year."},
	{"leverage", "verb", "By leveraging the memory, a team translates less."},
	{"purchase", "noun", "A purchase changes the current subscription."},
	{"purchase", "noun", "The function opens a page for a purchase or a change."},
	{"purchase", "noun", "Credit packs: 500K credits for $5, a one-time purchase."},
	{"purchase", "noun", "All purchases are final."},
	{"purchase", "verb", "Purchase more credits when you need them."},
	{"purchase", "verb", "You can purchase a license online."},
	{"purchase", "verb", "She purchased two seats in March."},
	{"implement", "noun", "The shop sells garden implements."},
	{"implement", "noun", "A plough is an implement that turns the soil."},
	{"implement", "verb", "Two backends implement the store, with different roles."},
	{"implement", "verb", "Implement the reader before the writer."},
	{"implement", "verb", "Implements the grammar rule."},
	{"implement", "verb", "A server that is implementing the protocol sends the version first."},
	{"implement", "verb", "Implements"},
	{"client", "noun", "Our clients pay by invoice."},
	{"client", "noun", "The client modules cannot import the server."},
	{"lead", "noun", "The sales team follows each lead."},
	{"lead", "noun", "The lead of the project approves the text."},
	{"lead", "noun", "New leads arrive every day."},
	{"lead", "verb", "Lead with the problem, then describe the mechanism."},
	{"lead", "verb", "A wrong form leads to a wrong finding."},
	{"lead", "verb", "Two settings lead to the same result."},
	{"issue", "noun", "Open an issue when a check is wrong."},
	{"issue", "noun", "The report lists the issues of each file."},
	{"issue", "verb", "The server issues a token for each person."},
	{"issue", "verb", "Issue a new key every year."},
	{"record", "noun", "Each record has a key and a value."},
	{"record", "verb", "Record the decision in the store."},
	{"review", "noun", "The text waits for review."},
	{"review", "verb", "Two people review each translation."},
	{"draft", "noun", "The first draft is ready."},
	{"draft", "verb", "The model drafts the missing translations."},
	{"present", "adjective", "The key is present in every file."},
	{"present", "noun", "We bought a present for the team."},
	{"present", "verb", "They present the results on Friday."},
	{"clean", "adjective", "Leave a clean working tree."},
	{"clean", "verb", "Clean the build folder first."},
	{"open", "adjective", "The file stays open during the run."},
	{"open", "verb", "Open the file in an editor."},
	{"fast", "adjective", "A fast check keeps people working."},
	{"fast", "adverb", "The check runs fast on a small file."},
	{"hard", "adjective", "Hard questions need a person."},
	{"hard", "adverb", "The team worked hard on the release."},
}
