package format

// MarkupRuleType names how a markup reader treats an element or an attribute.
// The names are the rule types of the Okapi markup filters, so an element or
// attribute rule written for Okapi's XML or HTML filter keeps its meaning in
// the XML and HTML readers. Each reader documents which types it applies.
type MarkupRuleType string

// Element rule types.
const (
	// MarkupTextUnit makes the element's content a block of its own.
	MarkupTextUnit MarkupRuleType = "TEXTUNIT"
	// MarkupInline makes the element an inline code inside the text around it.
	MarkupInline MarkupRuleType = "INLINE"
	// MarkupExclude keeps the element's content out of extraction.
	MarkupExclude MarkupRuleType = "EXCLUDE"
	// MarkupInclude extracts the element's content inside an excluded one.
	MarkupInclude MarkupRuleType = "INCLUDE"
	// MarkupGroup makes the element a container of blocks, never a block.
	MarkupGroup MarkupRuleType = "GROUP"
	// MarkupAttributesOnly marks an element whose content is held only in its
	// attributes.
	MarkupAttributesOnly MarkupRuleType = "ATTRIBUTES_ONLY"
	// MarkupPreserveWhitespace keeps the white space of the element's content.
	MarkupPreserveWhitespace MarkupRuleType = "PRESERVE_WHITESPACE"
)

// Attribute rule types.
const (
	// MarkupAttributeTrans makes the attribute's value a block of its own.
	MarkupAttributeTrans MarkupRuleType = "ATTRIBUTE_TRANS"
	// MarkupAttributeID makes the attribute's value the element's identifier.
	MarkupAttributeID MarkupRuleType = "ATTRIBUTE_ID"
	// MarkupAttributeWritable records the attribute as a property a target
	// may change.
	MarkupAttributeWritable MarkupRuleType = "ATTRIBUTE_WRITABLE"
	// MarkupAttributeReadOnly records the attribute as a property a target
	// keeps.
	MarkupAttributeReadOnly MarkupRuleType = "ATTRIBUTE_READONLY"
)

// MarkupConditionOp is the operator of an attribute condition on a markup rule.
type MarkupConditionOp string

// Condition operators. EQUALS, NOT_EQUALS and MATCHES are the Okapi markup
// filters' operators; the XML reader also takes the others.
const (
	MarkupEquals        MarkupConditionOp = "EQUALS"
	MarkupNotEquals     MarkupConditionOp = "NOT_EQUALS"
	MarkupMatches       MarkupConditionOp = "MATCHES"
	MarkupExists        MarkupConditionOp = "EXISTS"
	MarkupNotExists     MarkupConditionOp = "NOT_EXISTS"
	MarkupStartsWith    MarkupConditionOp = "STARTS_WITH"
	MarkupNotStartsWith MarkupConditionOp = "NOT_STARTS_WITH"
	MarkupEndsWith      MarkupConditionOp = "ENDS_WITH"
)
