package storeutil

// PgAsksForTranslation says block b has something to translate, in PostgreSQL.
// It is model.Block.AsksForTranslation over the stored columns: the block is
// translatable, and a run of its original is an inline code or has a character
// that is no white space. A block with words has one, so the original is read
// only of a block without words. PostgreSQL cannot read an original that holds
// a NUL character, in its text or in the data of a code, and such an original
// has content. CASE keeps the cast behind that question.
const PgAsksForTranslation = `(b.translatable AND CASE
	WHEN COALESCE(b.word_count, 0) > 0 THEN true
	WHEN COALESCE(b.source_json, '') = '' THEN false
	WHEN NOT pg_input_is_valid(b.source_json, 'jsonb') THEN true
	ELSE jsonb_path_exists(b.source_json::jsonb,
		'$[*] ? (@.type() == "object" && (!exists(@.text) || @.text like_regex "[^\\s\\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000]"))') END)`

// SQLiteAsksForTranslation is PgAsksForTranslation in SQLite.
const SQLiteAsksForTranslation = `(b.translatable AND (COALESCE(b.word_count, 0) > 0 OR EXISTS (
	SELECT 1 FROM json_each(NULLIF(b.source_json, '')) r WHERE r.type = 'object' AND (json_type(r.value, '$.text') IS NULL
		OR trim(json_extract(r.value, '$.text'), char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288)) <> ''))))`

// WhiteSpace is the characters unicode.IsSpace reports, for a trim in SQL that
// leaves nothing exactly where strings.TrimSpace leaves nothing.
const WhiteSpace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
