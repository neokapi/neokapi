package gfm

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// goldmark's two patterns, as its extension package writes them.
var (
	theirWWW = regexp.MustCompile(`^www\.[-a-zA-Z0-9@:%._\+~#=]{1,256}\.[a-z]+(?:[/#?][-a-zA-Z0-9@:%_\+.~#!?&/=\(\);,'">\^{}\[\]` + "`" + `]*)?`)
	theirURL = regexp.MustCompile(`^(?:http|https|ftp)://[-a-zA-Z0-9@:%._\+~#=]{1,256}\.[a-z]+(?::\d+)?(?:[/#?][-a-zA-Z0-9@:%_+.~#$!?&/=\(\);,'">\^{}\[\]` + "`" + `]*)?`)
)

// boundaries are host lengths around the bound of 256, and around the powers
// of two below it.
var boundaries = []int{0, 1, 2, 15, 16, 17, 31, 32, 33, 63, 64, 65, 240, 241, 254, 255, 256, 257, 258, 272, 511, 512, 513}

// sameEnd checks that an address ends where goldmark's pattern ends it.
func sameEnd(t *testing.T, rest string) {
	t.Helper()
	for _, p := range []struct {
		prefix string
		theirs *regexp.Regexp
		ours   func([]byte) int
	}{
		{"www.", theirWWW, wwwEnd},
		{"http://", theirURL, urlEnd},
		{"https://", theirURL, urlEnd},
		{"ftp://", theirURL, urlEnd},
	} {
		line := []byte(p.prefix + rest)
		want := -1
		if m := p.theirs.FindIndex(line); m != nil {
			want = m[1]
		}
		require.Equal(t, want, p.ours(line), "%q", line)
	}
}

func TestAddressEndsWhereGoldmarkEndsIt(t *testing.T) {
	t.Parallel()
	ends := []string{"", ".", ".com", ".com/a?b=c", ".com:80/x", ".COM", " .com", ".c.d.e", "é.com"}
	for _, n := range boundaries {
		for _, end := range ends {
			sameEnd(t, strings.Repeat("a", n)+end)
			// A dot on each side of the length gives the match two places to end.
			sameEnd(t, strings.Repeat("a", n)+".org"+strings.Repeat("b", 20)+end)
			for _, m := range []int{1, 16, 17, 255, 256, 257} {
				sameEnd(t, strings.Repeat("a", n)+".x"+strings.Repeat("-", m)+end)
			}
		}
	}
}

func TestGeneratedAddressEndsWhereGoldmarkEndsIt(t *testing.T) {
	t.Parallel()
	const some = "ab.-Z9@:%_+~#=/?&()<> \n$!;,'\">^{}[]`\\|*\t\x00é.a.a.a:1:2"
	r := rand.New(rand.NewPCG(1, 2))
	for range 5_000 {
		n := boundaries[r.IntN(len(boundaries))] + r.IntN(5)
		b := make([]byte, n)
		// Mostly host characters, so that a run reaches the bound.
		for i := range b {
			b[i] = 'a'
			if r.IntN(12) == 0 {
				b[i] = some[r.IntN(len(some))]
			}
		}
		sameEnd(t, string(b)+".com")
	}
}

// Every byte, in each place an address reads one.
func TestAddressTakesTheSameBytes(t *testing.T) {
	t.Parallel()
	for i := range 256 {
		c := string([]byte{byte(i)})
		for _, rest := range []string{
			c, "a" + c, "a" + c + ".com", "a." + c, "a.b" + c, "a.b" + c + "1", "a.b:" + c, "a.b:1" + c, "a.b/" + c, "a.b/c" + c + "d", "a.b" + c + "c",
		} {
			sameEnd(t, rest)
		}
	}
}

// tree writes out a document's nodes with everything a reader takes from them.
func tree(source string, extender goldmark.Extender) string {
	src := []byte(source)
	doc := goldmark.New(goldmark.WithExtensions(extender)).Parser().Parse(text.NewReader(src))
	var b strings.Builder
	level := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			level--
			return ast.WalkContinue, nil
		}
		fmt.Fprintf(&b, "%s%s pos=%d", strings.Repeat(" ", level), n.Kind(), n.Pos())
		level++
		if n.Type() != ast.TypeInline {
			fmt.Fprintf(&b, " blank=%t lines=%v", n.HasBlankPreviousLines(), n.Lines().Sliced(0, n.Lines().Len()))
		}
		switch n := n.(type) {
		case *ast.Text:
			fmt.Fprintf(&b, " %v soft=%t hard=%t raw=%t", n.Segment, n.SoftLineBreak(), n.HardLineBreak(), n.IsRaw())
		case *ast.AutoLink:
			fmt.Fprintf(&b, " %d %q %q %q", n.AutoLinkType, n.Protocol, n.URL(src), n.Label(src))
		case *ast.Link:
			fmt.Fprintf(&b, " %q %q", n.Destination, n.Title)
		case *ast.Emphasis:
			fmt.Fprintf(&b, " %d", n.Level)
		case *east.TaskCheckBox:
			fmt.Fprintf(&b, " %t", n.IsChecked)
		case *east.Table:
			fmt.Fprintf(&b, " %v", n.Alignments)
		case *east.TableCell:
			fmt.Fprintf(&b, " %v", n.Alignment)
		}
		b.WriteByte('\n')
		return ast.WalkContinue, nil
	})
	return b.String()
}

func sameTree(t *testing.T, source string) {
	t.Helper()
	require.Equal(t, tree(source, extension.GFM), tree(source, Parsers), "%q", source)
}

func TestSameTreeAsGoldmark(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../testdata/*.md")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		sameTree(t, string(src))
	}

	for _, source := range []string{
		"See www.example.com. Or (https://example.com/a_(b)), http://a.b/c&amp; x\n",
		"Write to someone@example.net, a.b-c_d@example.co.uk. not@this- nor a@b\n",
		"*www.example.com* _http://x.yz_ ~ftp://x.yz/~ [www.in.label](http://a.bc)\n",
		"www.example.com?q=(a)) www.example.com/;x&copy; http://[::1]/ mailto:a@b.cd\n",
		"~one~ ~~two~~ ~~~three~~~ ~~a ~b~ c~~ ~~ not ~~ a~~b~~c\n",
		"- [x] done\n- [ ] open\n- [X] also\n- [y] text\n- a [x] text\n\n[x] text\n\n1. [x]\n\n   [ ] second\n",
		"a | b\n:-|-:\n1 | 2 | 3\n4\n\n|c|\n|:-:|\n",
		"text before\na | b\n--|--\n`x \\| y` \\| z | `a\\|b\\|c` `d\\|e`\n",
		"| a |\n| - | - |\n\n| - |\n| - |\n| - |\n\n    a | b\n    - | -\n",
		"> | a | b |\n> |---|---|\n> | `x\\|` | \\| |\nlazy | row\n",
	} {
		sameTree(t, source)
	}
	for _, n := range boundaries {
		host := strings.Repeat("a", n) + ".com"
		sameTree(t, "See www."+host+" and http://"+host+"/x and "+host+".\n")
	}
}

// pieces are what the generated documents are made of: the characters the four
// parsers look at, and the ones that end what they read.
var pieces = []string{
	"~", "~~", "|", "\\|", "`", "``", "\\", "[x]", "[ ]", "[", "]", "(", ")", "- ", "1. ", "> ", "\n", "\n\n", " ", "\t",
	":-", "-:", "---", ":-:", "|-|-|\n", "a | b\n-|-\n", "*", "_", "**", "www.", "www.a.bc", "http://", "https://d.ef/g",
	"ftp://", "x@y.zw", "@", ".", ".com", ";", "&amp;", "!", "?", ":", "word", "é", "<b>", "\r\n", "    ", "# ",
}

func TestSameTreeForGeneratedDocuments(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(3, 4))
	for range 20_000 {
		var b strings.Builder
		for range 1 + r.IntN(24) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		sameTree(t, b.String())
	}
}
