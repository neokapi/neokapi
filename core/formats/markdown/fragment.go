package markdown

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// FragmentMarkdown renders a single projection RenderNode (e.g. from
// projection.ProjectBlock) to a Markdown fragment — no document scaffold. It is
// the per-block projection serializer behind `kapi inspect --render md` and the
// convert-lab Blocks tab: the render AST the document writer emits, one node at
// a time.
func FragmentMarkdown(node *projection.RenderNode) string {
	if node == nil {
		return ""
	}
	switch node.Role {
	case projection.RoleDocument:
		parts := make([]string, 0, len(node.Children))
		for _, c := range node.Children {
			parts = append(parts, FragmentMarkdown(c))
		}
		return strings.Join(parts, "\n\n")
	case model.RoleTable:
		return fragmentTableMarkdown(node)
	case model.RoleList:
		var b strings.Builder
		for i, c := range node.Children {
			if i > 0 {
				b.WriteByte('\n')
			}
			marker := "- "
			if node.Ordered {
				marker = fmt.Sprintf("%d. ", i+1)
			}
			b.WriteString(marker + renderInlineMarkdown(c.Runs))
		}
		return b.String()
	case model.RoleHeading, model.RoleTitle:
		lvl := min(max(node.Level, 1), 6)
		return strings.Repeat("#", lvl) + " " + renderInlineMarkdown(node.Runs)
	case model.RoleCode:
		return "```" + node.Props[model.PropCodeLanguage] + "\n" + model.RunsText(node.Runs) + "\n```"
	default:
		// paragraph / caption / table-cell / list-item alone: inline content.
		return renderInlineMarkdown(node.Runs)
	}
}

func fragmentTableMarkdown(node *projection.RenderNode) string {
	grid, width := projection.TableCells(node)
	if width == 0 {
		return ""
	}
	cells := func(row []projection.TableNodeCell) []string {
		out := make([]string, width)
		for _, c := range row {
			var lines []string
			for _, leaf := range c.Node.Leaves() {
				lines = append(lines, escapeTableCell(renderInlineMarkdown(leaf.Runs)))
			}
			out[c.Column] = strings.Join(lines, cellLineBreak)
		}
		return out
	}
	line := func(c []string) string { return "| " + strings.Join(c, " | ") + " |" }
	var b strings.Builder
	b.WriteString(line(cells(grid[0])))
	b.WriteByte('\n')
	sep := make([]string, width)
	for i := range sep {
		sep[i] = "---"
	}
	b.WriteString(line(sep))
	for _, r := range grid[1:] {
		b.WriteByte('\n')
		b.WriteString(line(cells(r)))
	}
	return b.String()
}
