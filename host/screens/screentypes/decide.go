package screentypes

// RulesDecideViewDTO is every question Decide asks about one project.
type RulesDecideViewDTO struct {
	// Project is the project's workspace key, and ProjectName what a person
	// calls it.
	Project     string            `json:"project"`
	ProjectName string            `json:"project_name"`
	Decisions   []RuleDecisionDTO `json:"decisions"`
	// Rules, Suggested and Narrowed are the counts `kapi rules list` opens
	// with: the rules in force, the suggestions waiting and the rules that
	// hold in only part of the project.
	Rules     int `json:"rules"`
	Suggested int `json:"suggested"`
	Narrowed  int `json:"narrowed"`
	// Looking reports the first look at the project in progress: more questions
	// can follow, so an empty list is not the answer.
	Looking bool `json:"looking,omitempty"`
}

// RuleDecisionDTO is one question.
type RuleDecisionDTO struct {
	// ID names the suggestion; a disagreement has none, and each option
	// carries its side's.
	ID    string `json:"id,omitempty"`
	Short string `json:"short,omitempty"`
	// Kind is "name", "word", "note", "memory", "voice" or "disagreement".
	Kind     string `json:"kind"`
	Question string `json:"question"`
	// Reason says what a disagreement is about.
	Reason   string `json:"reason,omitempty"`
	Sentence string `json:"sentence"`
	// Label is the wording the question is about, for its row in the list,
	// and Avoided how many wordings a word rule's check reports.
	Label   string `json:"label"`
	Avoided int    `json:"avoided"`
	// Options are the forms of a name or the sides of a disagreement, the
	// most used first. Chosen is the option a keep takes unless the person
	// picks another.
	Options []RuleOptionDTO `json:"options"`
	Chosen  int             `json:"chosen"`
	// Other reports a question that takes a form the person types: a name.
	Other bool `json:"other"`
	// Uncounted marks a question asked without its counts: Blocks, Files,
	// Consequence and Reported say nothing yet, and the options stand in the
	// order they were recorded in.
	Uncounted bool `json:"uncounted,omitempty"`
	// Consequence says what keeping it does, for a question with no options,
	// and Reported where a check then reports it.
	Consequence string      `json:"consequence,omitempty"`
	Reported    ReportedDTO `json:"reported"`
	// Also is the other forms of the words the rule avoids, for a person to
	// accept with it.
	Also *OfferDTO `json:"also,omitempty"`
	// Seen is the sentence the suggestion was seen in, and its file. SeenAt
	// is its place in the project's source as it is now, and SeenLost why
	// there is none: "document" for a file the project does not hold, "text"
	// for one that does not hold the sentence, and "several" for one that
	// holds it more than once.
	Seen     *ContextEvidenceDTO `json:"seen,omitempty"`
	SeenAt   *PlaceDTO           `json:"seen_at,omitempty"`
	SeenLost string              `json:"seen_lost,omitempty"`
	// Applies is where a kept rule holds.
	Applies    string          `json:"applies"`
	RecordedBy ContextActorDTO `json:"recorded_by"`
	// Times is how often they suggested it and LastAt when last (RFC 3339),
	// for a suggestion said more than once. One answer settles all of them.
	Times  int    `json:"times,omitempty"`
	LastAt string `json:"last_at,omitempty"`
	// Voice is what accepting a suggested edit of a voice changes.
	Voice *VoiceQuestionDTO `json:"voice,omitempty"`
	// ProposedBy are the members whose keep of the suggestion waits for
	// another member's approval, on a surface that holds keeps for review.
	// Each option of a disagreement carries its side's.
	ProposedBy []ContextActorDTO `json:"proposed_by,omitempty"`
	// Assignee is the member the question is assigned to, on a surface that
	// assigns questions to members.
	Assignee *ContextActorDTO `json:"assignee,omitempty"`
	// AssigneeID is the assigned member's user id, for a surface that picks
	// among the workspace's members.
	AssigneeID string `json:"assignee_id,omitempty"`
}

// RuleOptionDTO is one answer to a question.
type RuleOptionDTO struct {
	// Form is one wording of a name; ID, Short and Sentence name and state one
	// side of a disagreement.
	Form     string `json:"form,omitempty"`
	ID       string `json:"id,omitempty"`
	Short    string `json:"short,omitempty"`
	Sentence string `json:"sentence,omitempty"`
	// Blocks and Files count where the project's source writes it.
	Blocks int `json:"blocks"`
	Files  int `json:"files"`
	// Consequence says what keeping this option does, and Reported where a
	// check then reports it.
	Consequence string      `json:"consequence"`
	Reported    ReportedDTO `json:"reported"`
	// Also is the other forms of the words this option avoids.
	Also *OfferDTO `json:"also,omitempty"`
	// RecordedBy is who suggested the side, for a disagreement.
	RecordedBy *ContextActorDTO `json:"recorded_by,omitempty"`
	// ProposedBy are the members whose keep of the side waits for approval.
	ProposedBy []ContextActorDTO `json:"proposed_by,omitempty"`
}

// ReportedDTO is what a check reports once a rule is kept.
type ReportedDTO struct {
	// Blocks counts the blocks that write a wording the rule avoids, and
	// Places are the first of them, each at such a wording.
	Blocks int        `json:"blocks"`
	Places []PlaceDTO `json:"places"`
}

// PlaceDTO is the address of a place in a document, in the fields of a
// kapi.passage/v1 address.
type PlaceDTO struct {
	Doc        string `json:"doc"`
	Block      string `json:"block,omitempty"`
	Words      string `json:"words,omitempty"`
	Occurrence int    `json:"occurrence,omitempty"`
}

// RuleConsequenceDTO is what a keep does that its question does not state: one
// with a form the person typed, or with some of the forms that were offered.
type RuleConsequenceDTO struct {
	Consequence string      `json:"consequence"`
	Reported    ReportedDTO `json:"reported"`
	// Also is the forms offered with the typed form.
	Also *OfferDTO `json:"also,omitempty"`
}

// OfferDTO is the regular forms of a rule's words that the rule leaves out.
// The question's own consequence is for the words alone, and this one is for
// the words with all the forms. An answer sends back the forms the person
// accepted: a rule gets no form that nobody was shown.
type OfferDTO struct {
	Forms       []FormOfferDTO `json:"forms"`
	Consequence string         `json:"consequence"`
	Reported    ReportedDTO    `json:"reported"`
}

// FormOfferDTO is one form: "clients" of the word "client", with "guests" to
// write in its place. Replacement is empty when the rule has no word to write,
// or when the spelling does not give the form of that word.
type FormOfferDTO struct {
	Word        string `json:"word"`
	Form        string `json:"form"`
	Replacement string `json:"replacement,omitempty"`
}

// RuleDecideResultDTO is what one answer recorded.
type RuleDecideResultDTO struct {
	// Answer is "keep", "drop" or "later".
	Answer string `json:"answer"`
	// Kept and Dropped count the operations the answer recorded; a choice
	// between two sides keeps one and drops the rest.
	Kept    int `json:"kept"`
	Dropped int `json:"dropped"`
	// Later counts the suggestions left waiting, which records nothing.
	Later int `json:"later"`
	// ProposedBy are the members whose change to the rule still waits for a
	// reviewer: the member who answered may not decide it, so the answer
	// stands as a suggestion beside it.
	ProposedBy []ContextActorDTO `json:"proposed_by,omitempty"`
}
