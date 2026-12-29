package openxml

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsStructurallyEmptyDMLBlockProperties(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "empty pPr",
			raw:  "<a:pPr></a:pPr>",
			want: true,
		},
		{
			name: "pPr with empty defRPr",
			raw:  "<a:pPr><a:defRPr></a:defRPr></a:pPr>",
			want: true,
		},
		{
			name: "pPr with defRPr carrying attributes",
			raw:  `<a:pPr><a:defRPr sz="800"></a:defRPr></a:pPr>`,
			want: false,
		},
		{
			name: "pPr with defRPr carrying child element",
			raw:  `<a:pPr><a:defRPr><a:latin typeface="Arial"></a:latin></a:defRPr></a:pPr>`,
			want: false,
		},
		{
			name: "pPr with attributes on outer element",
			raw:  `<a:pPr lvl="1"></a:pPr>`,
			want: false,
		},
		{
			name: "non-pPr element",
			raw:  "<a:rPr></a:rPr>",
			want: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, isStructurallyEmptyDMLBlockProperties(c.raw))
		})
	}
}
