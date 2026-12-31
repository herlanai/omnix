package knowledge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestLocalMixedLanguageSearch(t *testing.T) {
	store, err := NewLocal([]Document{
		{ID: "setup", Title: "OmniX guide", Content: "如何重启服务？在控制面板点击 Restart。"},
		{ID: "policy", Title: "OmniX 售后政策", Content: "Refund 退款期限为签收后七天。"},
		{ID: "orders", Title: "订单", Content: "Orders remain in processing until shipped."},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"OMNIX退款期限", "请问退款期限是多少？", "How do I get a refund?", "款", "售后政策"} {
		got, err := store.Search(t.Context(), query, 1)
		if err != nil || len(got) != 1 || got[0].DocumentID != "policy" || got[0].DatasetID != "local" ||
			got[0].Title != "OmniX 售后政策" || got[0].ID == "" || !(got[0].Score > 0 && got[0].Score < 1) {
			t.Errorf("query %q got %+v, %v", query, got, err)
		}
	}
	for _, query := range []string{"", "?!", "退货", "如何重置密码", "What is the weather in Tokyo?"} {
		got, err := store.Search(t.Context(), query, 10)
		if err != nil || len(got) != 0 {
			t.Errorf("irrelevant hits for %q: %+v, %v", query, got, err)
		}
	}
}

func TestLocalIgnoreQuestionFillers(t *testing.T) {
	store, err := NewLocal([]Document{
		{ID: "expenses", Content: "差旅报销需要发票，10 天内提交。"},
		{ID: "devices", Content: "设备借用期限为 14 天，需要延期请提前申请。"},
		{ID: "leave", Content: "年假最多可以结转 5 天。"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for query, id := range map[string]string{
		"差旅报销需要哪些材料？":  "expenses",
		"设备可以借用多久？":    "devices",
		"年假最多可以结转多少天？": "leave",
	} {
		got, err := store.Search(t.Context(), query, 5)
		if err != nil || len(got) != 1 || got[0].DocumentID != id {
			t.Errorf("%q matched unrelated documents: %+v, %v", query, got, err)
		}
	}
}

func TestLocalChunkBoundaries(t *testing.T) {
	first := "## 方法\n" + strings.Repeat("文", 290)
	second := strings.Repeat("章", 300)
	// The last section forces a hard cut between two significant runes.
	last := "# Test\n" + strings.Repeat("中", localChunkRunes-8) + "跨界" + strings.Repeat("文", 1100)
	text := first + "\r\n\r\n" + second + "\r\n" + last
	parts := localChunks(text)
	if len(parts) < 5 || parts[0] != first || parts[1] != second || !strings.HasPrefix(parts[2], "# Test\n") {
		t.Fatalf("unexpected heading or paragraph split: %q", parts)
	}
	for _, part := range parts {
		if !utf8.ValidString(part) || utf8.RuneCountInString(part) > localChunkRunes {
			t.Errorf("invalid chunk %q", part)
		}
	}
	store, err := NewLocal([]Document{{ID: "doc", Content: text}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Search(t.Context(), "跨界", 5)
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Content, "跨界") {
		t.Fatalf("lost token at chunk boundary: %+v, %v", got, err)
	}
}

func TestLocalStableCitationsAndConcurrentUse(t *testing.T) {
	docs := []Document{{ID: "b", Content: "# Repeat\nexample\n# Repeat\nexample"}, {ID: "a", Content: "# Repeat\nexample"}}
	store, err := NewLocal(docs)
	if err != nil {
		t.Fatal(err)
	}
	want, err := store.Search(t.Context(), "Repeat example", 4)
	if err != nil || len(want) != 2 || want[0].DocumentID != "a" || want[0].ID == want[1].ID {
		t.Fatal(want, err)
	}
	slices.Reverse(docs)
	reordered, err := NewLocal(docs)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			got, err := reordered.Search(t.Context(), "Repeat example", 4)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("unstable results: %+v, %v", got, err)
				return
			}
			got[0].Content = "caller modified"
		})
	}
	wg.Wait()
}

func TestLocalInvalidDocumentsAndCancellation(t *testing.T) {
	d := Document{ID: "one", Content: "text"}
	for _, docs := range [][]Document{{d, d}, {{ID: "x", Content: " "}}, {{Content: "hello"}}, {{ID: "x", Content: "\xff"}}} {
		if _, err := NewLocal(docs); err == nil {
			t.Errorf("accepted invalid corpus %q", docs)
		}
	}
	store, err := NewLocal([]Document{d})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.Search(ctx, "text", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := store.Search(t.Context(), "text", 0); err == nil {
		t.Error("accepted invalid limit")
	}
	if _, err := store.Search(t.Context(), strings.Repeat("x", 4097), 1); err == nil {
		t.Error("accepted oversized query")
	}
}
