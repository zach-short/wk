package board

import (
	"slices"
	"testing"
)

func TestBracketsArePartOfAName(t *testing.T) {
	checkParse(t,
		"`web/app/[slug]/page.tsx`; `web/app/[slug]/`; `web/app/[slug]/**`; `web/app/(tabs)/[...rest]/page.tsx`; `web/app/[[...all]]/`",
		[]string{"web/app/[slug]/page.tsx", "web/app/[slug]/", "web/app/(tabs)/[...rest]/page.tsx", "web/app/[[...all]]/"}, nil)
	checkParse(t, "`../[slug]/a.ts`; `main..HEAD`; `a/[..]/b.ts`; `a/[...x]/../b.ts`",
		nil, []string{"../[slug]/a.ts", "main..HEAD", "a/[..]/b.ts", "a/[...x]/../b.ts"})
}

func TestExpandReadsBracketsAsText(t *testing.T) {
	files := []string{"app/[...rest]/page.tsx", "app/[slug]/edit.tsx", "app/[slug]/page.tsx", "app/l/page.tsx", "app/s/page.tsx"}
	for _, tc := range []struct {
		pattern string
		want    []string
	}{
		{"app/[slug]/*.tsx", []string{"app/[slug]/edit.tsx", "app/[slug]/page.tsx"}},
		{"app/[slug]/edit*", []string{"app/[slug]/edit.tsx"}},
		{"app/[slug]/", []string{"app/[slug]/edit.tsx", "app/[slug]/page.tsx"}},
		{"app/[*]/page.tsx", []string{"app/[...rest]/page.tsx", "app/[slug]/page.tsx"}},
		{"app/?/page.tsx", []string{"app/l/page.tsx", "app/s/page.tsx"}},
		{"app/**/page.tsx", []string{"app/[...rest]/page.tsx", "app/[slug]/page.tsx", "app/l/page.tsx", "app/s/page.tsx"}},
	} {
		matched, unmatched := Expand([]string{tc.pattern}, files)
		if !slices.Equal(matched, tc.want) || len(unmatched) != 0 {
			t.Errorf("Expand(%q) = %q, unmatched %q; want %q", tc.pattern, matched, unmatched, tc.want)
		}
	}
}
