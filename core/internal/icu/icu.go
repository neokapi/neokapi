//go:build cgo

package icu

// The tokenizer C source (fts5_icu.c and fts5_icu.h, from
// cwt/fts5-icu-tokenizer) is compiled with SQLITE_CORE, so it calls SQLite
// functions directly instead of through the extension API. Those functions
// come from mattn/go-sqlite3, which this package imports so that every binary
// holding the tokenizer also holds SQLite.

// #cgo CFLAGS: -DSQLITE_CORE -DSQLITE_ENABLE_FTS5
// #cgo pkg-config: icu-uc icu-i18n
//
// #include <stdlib.h>
// #include "sqlite3.h"
// #include <unicode/utypes.h>
// #include <unicode/ubrk.h>
//
// // The init function defined in fts5_icu.c. With SQLITE_CORE the
// // SQLITE_EXTENSION_INIT1/INIT2 macros are no-ops, so pApi is unused.
// extern int sqlite3_ftsicu_init(sqlite3 *db, char **pzErrMsg,
//                                const sqlite3_api_routines *pApi);
//
// static void register_icu_auto_extension(void) {
//     sqlite3_auto_extension(
//         (void(*)(void))sqlite3_ftsicu_init
//     );
// }
//
// // open_sentence_breaker opens a sentence BreakIterator for the given
// // locale, with no text. Returns NULL and sets *status on failure.
// static UBreakIterator *open_sentence_breaker(const char *locale,
//                                              UErrorCode *status) {
//     return ubrk_open(UBRK_SENTENCE, locale, NULL, 0, status);
// }
//
// // sentence_breaks sets the iterator's text and writes every boundary after
// // the first to out, which holds len entries, returning how many it wrote, or
// // -1 with *status set when the text cannot be set.
// static int32_t sentence_breaks(UBreakIterator *bi, const UChar *text,
//                                int32_t len, int32_t *out,
//                                UErrorCode *status) {
//     ubrk_setText(bi, text, len, status);
//     if (U_FAILURE(*status)) {
//         return -1;
//     }
//     int32_t n = 0;
//     ubrk_first(bi);
//     for (int32_t pos = ubrk_next(bi); pos != UBRK_DONE && n < len; pos = ubrk_next(bi)) {
//         out[n++] = pos;
//     }
//     return n;
// }
import "C"

import (
	"fmt"
	"sync"
	"unsafe"

	_ "github.com/mattn/go-sqlite3" // the SQLite the tokenizer calls into
)

// RegisterFTS5Tokenizer registers the ICU tokenizer as an SQLite
// auto-extension, so it is available on every connection opened afterwards,
// with no ConnectHook or dynamic loading.
func RegisterFTS5Tokenizer() {
	C.register_icu_auto_extension()
}

// SentenceBreaks runs ICU's sentence BreakIterator over UTF-16 text and
// returns every boundary after the first, in increasing order: the interior
// boundaries and then len(text). locale is an ICU locale name such as "en_US";
// an empty or unknown one uses ICU's root rules. It is safe for concurrent
// use: each call holds an iterator no other call holds.
func SentenceBreaks(text []uint16, locale string) ([]int, error) {
	if len(text) == 0 {
		return nil, nil
	}
	bi, err := sentenceBreakers.get(locale)
	if err != nil {
		return nil, err
	}
	defer sentenceBreakers.put(locale, bi)

	// C.CBytes copies the text into C memory this function owns and frees;
	// ICU only reads it, and the iterator is given new text before its next
	// use. UChar is a 16-bit unit in native byte order, which is how the Go
	// runtime laid out the slice.
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&text[0])), len(text)*2)
	cText := (*C.UChar)(C.CBytes(raw))
	defer C.free(unsafe.Pointer(cText))

	out := make([]C.int32_t, len(text))
	var status C.UErrorCode
	n := C.sentence_breaks(bi, cText, C.int32_t(len(text)), &out[0], &status)
	if int(status) > 0 || n < 0 {
		return nil, fmt.Errorf("ubrk_setText failed (locale %q): %s", locale, C.GoString(C.u_errorName(status)))
	}
	breaks := make([]int, n)
	for i := range breaks {
		breaks[i] = int(out[i])
	}
	return breaks, nil
}

// breakerPool keeps sentence iterators for reuse, by locale. Opening one loads
// the locale's rules, which costs more than breaking a short text. An iterator
// is held by one call at a time, and an idle one holds no text a caller owns.
type breakerPool struct {
	mu   sync.Mutex
	idle map[string][]*C.UBreakIterator
}

// maxIdleBreakers bounds the idle iterators kept for one locale; one put back
// beyond it is closed.
const maxIdleBreakers = 32

var sentenceBreakers = &breakerPool{idle: map[string][]*C.UBreakIterator{}}

// get returns an idle iterator for locale, or opens one.
func (p *breakerPool) get(locale string) (*C.UBreakIterator, error) {
	p.mu.Lock()
	if list := p.idle[locale]; len(list) > 0 {
		bi := list[len(list)-1]
		p.idle[locale] = list[:len(list)-1]
		p.mu.Unlock()
		return bi, nil
	}
	p.mu.Unlock()
	cLocale := C.CString(locale)
	defer C.free(unsafe.Pointer(cLocale))
	var status C.UErrorCode
	bi := C.open_sentence_breaker(cLocale, &status)
	if int(status) > 0 || bi == nil {
		return nil, fmt.Errorf("ubrk_open failed (locale %q): %s", locale, C.GoString(C.u_errorName(status)))
	}
	return bi, nil
}

// put returns bi, taken from get for locale, for reuse.
func (p *breakerPool) put(locale string, bi *C.UBreakIterator) {
	p.mu.Lock()
	if list := p.idle[locale]; len(list) < maxIdleBreakers {
		p.idle[locale] = append(list, bi)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	C.ubrk_close(bi)
}
