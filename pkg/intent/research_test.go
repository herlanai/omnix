package intent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDecisions(t *testing.T) {
	for route, texts := range map[Route][]string{
		History: {
			"你搜索了什么内容吗", "你搜索了什么东西吗？", "你查过资料吗？", "刚才是联网查的吗", "你查了哪些网站", "你有搜索吗", "有参考资料吗", "这些内容有依据吗", "这个 PPT 的数据哪来的", "刚才的答案有什么出处", "你搜到什么了", "你用的什么关键词？", "你有没有查过这个价格", "你刚才为什么搜索了天气", "上面的内容从哪里查到的", "回答有引用来源吗", "这份演讲稿是你编的吗", "上面的数据来源是什么", "哪来的结论？", "你是否联网", "你刚才搜索的是什么", "上一个回答参考了什么", "刚才有没有联网检索", "来源？", "你上网搜了吗", "别再搜，告诉我刚才搜了什么", "Did you look that up?", "What did you search for?", "Which sources did you use?", "Have you actually searched the web?", "Did you search for Tesla today?", "Where did you find this?",
		},
		Help:    {"你能搜索吗", "你有联网搜索能力吗", "现在可以上网吗", "Can you search the web?"},
		Search:  {"请帮我搜索 Go 新版本", "搜索一下 GitHub Markdown 文件", "查一下今年跨年演讲的大纲是什么", "搜索天气", "搜一下罗振宇", "你搜索一下北京天气", "请查询苹果公司财报", "Search for paper", "please look up Go", "帮我搜索有哪些新的公开资料"},
		Direct:  {"不要搜索，直接给我一份模板", "今天不要联网，写个故事", "翻译“你搜索了什么内容吗”", "搜索引擎怎么工作的？", "你能把‘搜索’翻译成英语吗", "润色这段新闻", "Search engine optimization 是什么？", "帮我写个童话故事", "只用我提供的资料总结今年新闻", "不要访问互联网，给我一个方案", "查询我的订单", "执行测试命令", "禁止联网搜索，直接说你的看法", "Do not search the web. Answer using my notes", "你好", "统计字数", "搜一下聊天记录"},
		Reuse:   {"把刚才的内容做成一份 PPT", "整理成 Markdown", "请按上面的来源继续", "Turn the above into slides", "只用已有资料，整理成表格"},
		Decide:  {"请给我做一个 2026 年度回顾 PPT", "今天的上海天气如何", "今年罗振宇跨年演讲的大纲是什么", "请帮我写一份行业研究报告", "Go 的最新版本是什么？", "为什么天空呈蓝色？", "介绍一下地球的自转", "再去核实一下你给的结论", "What changed this year?", "Compare Go and Java"},
		Clarify: {"搜索", "联网搜一下", "查一下这个"},
	} {
		for _, s := range texts {
			d := Inspect(Request{Text: s, HasEvidence: route == Reuse})
			if d.Route != route {
				t.Errorf("%q = %+v want %s", s, d, route)
			}
		}
	}
}

func TestNoInferredAuthority(t *testing.T) {
	never := func(context.Context, string, string) (string, error) { t.Fatal("called classifier"); return "", nil }
	for _, r := range []Request{
		{Text: "你搜索了什么内容吗"},
		{Text: "搜索 foo", LocalOnly: true},
		{Text: "/search 你搜索了什么", Literal: true, Subject: "你搜索了什么"},
		{Text: "我不想联网，不要搜索，帮我写个草稿"},
	} {
		d, err := Resolve(t.Context(), r, never)
		if err != nil || (d.Route == Search) != r.Literal {
			t.Fatal(d, err)
		}
	}
	r := Request{Text: "帮我梳理今年全球汽车销量，给我做个 PPT", Document: true}
	for out, route := range map[string]Route{
		`{"route":"search","query":"今年 全球 汽车 销量"}`:         Search,
		`{"route":"search","query":"天气"}`:                  Clarify,
		`{"route":"search","query":"https://example.org"}`: Clarify,
		`{"route":"search","query":"销量 + 私有资料"}`:           Clarify,
		`{"route":"search","query":""}`:                    Clarify,
		`{"route":"history"}`:                              Clarify,
		`{"route":"reuse"}`:                                Clarify,
		`{"route":"direct","query":"汽车"}`:                  Clarify,
		`{"route":"execute"}`:                              Clarify,
		"plain answer":                                     Clarify,
	} {
		d, err := Resolve(t.Context(), r, func(ctx context.Context, sys, user string) (string, error) {
			if !strings.Contains(sys, "history") || !strings.Contains(user, r.Text) {
				t.Fatal(sys, user)
			}
			return out, nil
		})
		if d.Route != route || err != nil {
			t.Errorf("got %+v err=%v for %s", d, err, out)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Resolve(ctx, r, never); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestRepairKeepsUserTimeAndNoPreviousDraft(t *testing.T) {
	req := Request{Text: "给我做一份今年人工智能行业研究报告", Document: true}
	calls := 0
	d, err := Resolve(t.Context(), req, func(_ context.Context, sys, user string) (string, error) {
		calls++
		if strings.Contains(sys+user, "wrong term") {
			t.Error("replayed rejected text")
		}
		if calls == 1 {
			return `{"route":"search","query":"wrong term"}`, nil
		}
		return `{"route":"search","query":"人工智能 行业 研究"}`, nil
	})
	if err != nil || calls != 2 || d.Route != Search || d.Query != "今年 人工智能 行业 研究" {
		t.Fatal(d, err, calls)
	}
	if Anchored("Google latest update in 2026", "Go 20") || !Anchored("Google latest update in 2026", "Google update 2026") {
		t.Fatal("ASCII words should match as whole words")
	}
	for _, raw := range []string{"今天", "什么", "https://random.com", "123", "今年 什么"} {
		if _, ok := validateProposal(req, Inspect(req), `{"route":"search","query":"`+raw+`"}`); ok {
			t.Errorf("invalid: %s", raw)
		}
	}
}

func TestCurrentFactsCannotBecomeAnUnverifiedAnswer(t *testing.T) {
	for _, text := range []string{
		"今天上海天气如何", "欧元汇率现在是多少", "Who won the latest match? Give me the latest score",
		"What is the latest version of Go?", "把上面的报告结合最新的小米销量做成 PPT", "Update the above with current Tesla sales",
	} {
		r := Request{Text: text, HasEvidence: true, Document: strings.Contains(text, "PPT")}
		d := Inspect(r)
		if d.Route != Decide || !d.Required {
			t.Fatalf("%q -> %+v", text, d)
		}
		for _, proposal := range []string{`{"route":"direct"}`, `{"route":"history"}`, `{"route":"reuse"}`} {
			if _, ok := validateProposal(r, d, proposal); ok {
				t.Errorf("%q accepted %s", text, proposal)
			}
		}
	}
	for _, text := range []string{"把上面今年的销量做成 PPT", "不要联网，只使用上面的报告，加上我的最新批注"} {
		if d := Inspect(Request{Text: text, HasEvidence: true, Document: true}); d.Route != Reuse {
			t.Errorf("%q -> %+v", text, d)
		}
	}
	for _, text := range []string{"天气预报的原理是什么？", "市场份额怎么算？", "汇率是什么意思？"} {
		r := Request{Text: text}
		if _, ok := validateProposal(r, Inspect(r), `{"route":"direct"}`); !ok {
			t.Errorf("concept answer denied: %s", text)
		}
	}
}
