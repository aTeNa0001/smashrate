package vision

import (
	"fmt"
	"image"
	"sort"
	"strings"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// TextConflicts lists the select-box texts learned under more than one
// person: groups of roster-text templates within textSure bits of each
// other that carry two or more names. Such a text names nobody on the
// select screen, or names the wrong one of them. Each group is sorted by
// label, then id; default tags' templates are left out.
func TextConflicts(c *core.Core) ([][]core.Template, error) {
	all, err := c.Templates(KindRosterText)
	if err != nil {
		return nil, err
	}
	ts := all[:0:0]
	for _, t := range all {
		if !strings.HasPrefix(t.Label, "#") {
			ts = append(ts, t)
		}
	}
	// connected components over "within textSure"
	group := make([]int, len(ts))
	for i := range group {
		group[i] = -1
	}
	var out [][]core.Template
	for i := range ts {
		if group[i] >= 0 {
			continue
		}
		g := len(out)
		group[i] = g
		members := []core.Template{ts[i]}
		for queue := []int{i}; len(queue) > 0; queue = queue[1:] {
			for j := range ts {
				if group[j] < 0 && Hamming(ts[queue[0]].Hash, ts[j].Hash) <= textSure {
					group[j] = g
					members = append(members, ts[j])
					queue = append(queue, j)
				}
			}
		}
		labels := map[string]bool{}
		for _, m := range members {
			labels[m.Label] = true
		}
		if len(labels) < 2 {
			members = nil
		}
		sort.Slice(members, func(a, b int) bool {
			if members[a].Label != members[b].Label {
				return members[a].Label < members[b].Label
			}
			return members[a].ID < members[b].ID
		})
		out = append(out, members)
	}
	kept := out[:0]
	for _, g := range out {
		if g != nil {
			kept = append(kept, g)
		}
	}
	return kept, nil
}

// DescribeTexts says, for each name box of a select-screen frame, its text
// hash and the people whose learned texts are nearest (name:bits, at most
// four): what the select screen's reader goes by, without OCR. It returns
// nil when the frame shows no name boxes.
func DescribeTexts(c *core.Core, img image.Image) ([]string, error) {
	ts, err := c.Templates(KindRosterText)
	if err != nil {
		return nil, err
	}
	boxes, hidden := findNameBoxes(img)
	var out []string
	for i, b := range boxes {
		h := textHash(img, b)
		best := map[string]int{}
		for _, tp := range ts {
			if d := Hamming(tp.Hash, h); h != 0 {
				if v, ok := best[tp.Label]; !ok || d < v {
					best[tp.Label] = d
				}
			}
		}
		labels := make([]string, 0, len(best))
		for l := range best {
			labels = append(labels, l)
		}
		sort.Slice(labels, func(a, b int) bool {
			if best[labels[a]] != best[labels[b]] {
				return best[labels[a]] < best[labels[b]]
			}
			return labels[a] < labels[b]
		})
		var sb strings.Builder
		fmt.Fprintf(&sb, "%dP text=%016x", i+1, h)
		if hidden[i] {
			sb.WriteString(" (under a cursor)")
		}
		if h == 0 {
			sb.WriteString(" (no text found)")
		}
		for k := 0; k < len(labels) && k < 4; k++ {
			fmt.Fprintf(&sb, "  %s:%d", labels[k], best[labels[k]])
		}
		out = append(out, sb.String())
	}
	return out, nil
}
