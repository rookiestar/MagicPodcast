package stance

import "testing"

func TestKeepLocalCorrection(t *testing.T) {
	const first = "我支持延长借阅时长。"
	const other = "我反对增加借阅押金。"
	const retract = "这句话我收回。"
	for _, tc := range []struct {
		name, source, claim string
		want                bool
	}{
		{"撤回", first + retract, first, false},
		{"缩短摘取", first + retract, "支持延长借阅时长。", false},
		{"撤回负面表态", other + "我收回刚才这句话。", other, false},
		{"不代表自己", first + "这个说法并不代表我的立场。", first, false},
		{"后置说明转述", first + "这句话只是转述别人的意见。", first, false},
		{"后置反例", first + "前面这句话是我引用的反面例子。", first, false},
		{"逗号后的澄清", "我支持延长借阅时长，纯属误传。", first, false},
		{"隔行撤回", first + "\n" + retract, first, false},
		{"保留上下文", first + retract, first + retract, true},
		{"否定撤回", first + "这句话我不会收回。", first, true},
		{"询问是否撤回", first + "这句话我收回吗？当然不会。", first, true},
		{"别人的立场", first + "这句话不代表同事的观点。", first, true},
		{"相邻独立发言", first + other + retract, first, true},
		{"同句另一观点", "我支持延长借阅时长，我反对增加借阅押金。这句话我收回。", first, true},
		{"再次明确赞成", first + retract + first, first, true},
		{"撤回后新观点", first + retract + other, other, true},
		{"否定时态", "我支持延长借阅时长。现在我不支持延长借阅时长。", first, false},
		{"同一事项明确改口", first + "现在我反对延长借阅时长。", first, false},
		{"新立场独立可用", first + "现在我反对延长借阅时长。", "现在我反对延长借阅时长。", true},
		{"另一事项", first + "现在我反对增加借阅押金。", first, true},
		{"明确历史", "去年我支持延长借阅时长。现在我反对延长借阅时长。", "去年我支持延长借阅时长。", true},
		{"先宣布改口", first + "现在我改变主意了，我反对延长借阅时长。", first, false},
		{"不同人相反", first + "现在我同事不支持延长借阅时长。", first, true},
		{"说法传错", first + "这完全是误解。", first, false},
		{"时间词后置", first + "我现在反对延长借阅时长。", first, false},
		{"明确反悔", first + "我现在不再支持延长借阅时长。", first, false},
		{"保留原答", first + "现在我不支持延长借阅时长吗？我当然支持。", first, true},
		{"真实第三人", first + "主持人：我不支持延长借阅时长。", first, true},
		{"异主同题", first + "他不支持延长借阅时长。", first, true},
		{"否定相反态度", first + "现在我不反对延长借阅时长。", first, true},
		{"原句不含后置限定", first + "这句话不代表我的个人意见。", first, false},
		{"明确改为肯定", "我不支持延长借阅时长。我现在支持延长借阅时长。", "我不支持延长借阅时长。", false},
		{"问题不等于撤回", first + "我收回这句话的理由是什么？", first, true},
		{"改口仅涉及邻近主张", first + "我反对增加借阅押金。现在我赞成增加借阅押金。", first, true},
		{"标出他人发言", "主持人：" + first + "嘉宾：我不同意。", first, false},
		{"引号内他人发言", "主持人说：“" + first + "”", first, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, check := range []struct {
				name string
				ok   bool
			}{
				{"归属", AttributedClaim(tc.source, tc.source, tc.claim)},
				{"引文", QuoteSupported(tc.source, tc.source, tc.claim)},
				{"逐句", SentenceSupported(tc.source, tc.claim)},
			} {
				if check.ok != tc.want {
					t.Errorf("%s = %t, want %t", check.name, check.ok, tc.want)
				}
			}
		})
	}
}
