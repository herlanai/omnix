package intent

import "testing"

func TestFocus(t *testing.T) {
	for _, tc := range []struct{ prompt, negative, positive string }{
		{"今年跨年演讲的大纲是什么", "倒计时十天，演讲大纲尚未发布", "演讲全文整理，第一部分"},
		{"Send me the keynote transcript", "tickets on sale now", "The official event transcript"},
		{"去年的市场份额", "2026年行业回顾", "样本中的份额为 30%"},
	} {
		f := ResearchFocus(tc.prompt)
		if len(f.Terms) == 0 || f.Covered(tc.negative) || !f.Covered(tc.positive) {
			t.Error(tc)
		}
	}
	if f := ResearchFocus("查一下演讲在几号举办"); f.Name != "" || !f.Covered("") {
		t.Error(f)
	}
}
