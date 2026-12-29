package stance

import "testing"

func TestPreserveStanceOwnerAndScope(t *testing.T) {
	for _, tc := range []struct {
		name, source, claim string
		want                bool
	}{
		{"观点前的自述", "我的看法是我赞成延长借阅期限。", "我赞成延长借阅期限", true},
		{"前置本人引语", "我说：“我赞成延长借阅期限”。", "我赞成延长借阅期限", true},
		{"前置他人引语", "我同事说：“我赞成延长借阅期限”。", "我赞成延长借阅期限", false},
		{"修饰语不改变主语", "我特别支持延长借阅期限。", "我特别支持延长借阅期限", true},
		{"修饰语不改变立场", "我坚定支持延长借阅期限。", "我坚定支持延长借阅期限", true},
		{"保留第三方主语", "另一位馆员赞成延长借阅期限。", "另一位馆员赞成延长借阅期限", true},
		{"直接转写本人", "我赞成延长借阅期限。", "赞成延长借阅期限", true},
		{"否定保留", "我不赞成延长借阅期限。", "不赞成延长借阅期限", true},
		{"先问再答", "你赞成延长借阅期限？我赞成延长借阅期限。", "我赞成延长借阅期限", true},
		{"保留条件", "假定有足够的值班人员，我赞成延长借阅期限。", "假定有足够的值班人员，我赞成延长借阅期限", true},
		{"删除他人身份", "另一位馆员赞成延长借阅期限。", "赞成延长借阅期限", false},
		{"带第一人称的他人主语", "我的同事赞成延长借阅期限。", "赞成延长借阅期限", false},
		{"他人意见后有否认", "小林赞成延长借阅期限，但我不同意。", "赞成延长借阅期限", false},
		{"讨论的不是个人", "我们组的馆员赞成延长借阅期限。", "赞成延长借阅期限", false},
		{"引用后才说明来源", "“我赞成延长借阅期限”是小林的原话。", "我赞成延长借阅期限", false},
		{"引用后才说明是例子", "“我赞成延长借阅期限”，这是一句例句。", "我赞成延长借阅期限", false},
		{"来源在冒号前", "下面引用听众留言：我赞成延长借阅期限。", "我赞成延长借阅期限", false},
		{"去问号成表态", "我赞成延长借阅期限？你听错了。", "我赞成延长借阅期限", false},
		{"去半角问号成表态", "我赞成延长借阅期限?", "我赞成延长借阅期限", false},
		{"保留提问前的陈述", "我支持延长借阅期限，你猜后来怎么了？", "我支持延长借阅期限", true},
		{"前文有其他引语", "他说：“需要两位志愿者。”我赞成延长借阅期限。", "我赞成延长借阅期限", true},
		{"本人确认原话", "“我赞成延长借阅期限”是我亲口说的。", "我赞成延长借阅期限", true},
		{"假设中的立场", "举个例子，假如我赞成延长借阅期限，会怎样？", "我赞成延长借阅期限", false},
		{"丢弃假定", "假定有足够的值班人员，我赞成延长借阅期限。", "赞成延长借阅期限", false},
		{"把否认截成肯定", "我赞成延长借阅期限这种说法不对。", "我赞成延长借阅期限", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, quote := range []string{tc.claim, tc.source} {
				if got := AttributedClaim(tc.source, quote, tc.claim); got != tc.want {
					t.Errorf("timeline quote=%q: %v, want %v", quote, got, tc.want)
				}
			}
			if got := QuoteSupported(tc.source, tc.claim, tc.claim); got != tc.want {
				t.Errorf("expert claim: %v, want %v", got, tc.want)
			}
			if got := SentenceSupported(tc.source, tc.claim); got != tc.want {
				t.Errorf("episode claim: %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFirstPersonModifierCanBeOmittedInAnswer(t *testing.T) {
	for _, source := range []string{"我特别支持延长借阅期限。", "我坚定支持延长借阅期限。"} {
		if !SentenceSupported(source, "我支持延长借阅期限") {
			t.Errorf("first-person stance lost for %q", source)
		}
	}
}
