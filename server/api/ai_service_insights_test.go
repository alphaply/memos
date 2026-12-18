package api

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/usememos/memos/store"
)

func TestPlainMemoSnippet(t *testing.T) {
	content := "# 标题\n\n```go\ncode line\n```\n\n今天 **跑步** 五公里，看了 [文章](https://example.com) ![图片](img.png) and *happy* ~~old~~\n- 列表项"
	require.Equal(t, "标题 code line 今天 跑步 五公里，看了 文章 and happy old 列表项", plainMemoSnippet(content))

	long := strings.Repeat("字", referencedMemoSnippetRunes+10)
	snippet := plainMemoSnippet(long)
	require.Equal(t, referencedMemoSnippetRunes, len([]rune(snippet)))
	require.True(t, strings.HasSuffix(snippet, "…"))
}

func TestBuildReferencedMemo(t *testing.T) {
	memo := &store.Memo{
		UID:       "uid1",
		Content:   "# Heading\n\n**hello** world",
		CreatedTs: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Unix(),
	}
	ref := buildReferencedMemo(memo)
	require.NotNil(t, ref)
	require.Equal(t, "memos/uid1", ref.Name)
	require.Equal(t, "Heading hello world", ref.Snippet)
	require.Equal(t, "2026-12-01", ref.CreateTime)
	require.Nil(t, buildReferencedMemo(nil))
}

func TestBuildReferencedMemosOrderAndLookup(t *testing.T) {
	memos := []*store.Memo{
		{UID: "a", Content: "First", CreatedTs: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{UID: "b", Content: "Second", CreatedTs: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC).Unix()},
	}
	refs := buildReferencedMemos([]string{"memos/b", "memos/unknown", "memos/b", "memos/a"}, memos)
	require.Len(t, refs, 2)
	require.Equal(t, "memos/b", refs[0].Name)
	require.Equal(t, "Second", refs[0].Snippet)
	require.Equal(t, "2026-12-02", refs[0].CreateTime)
	require.Equal(t, "memos/a", refs[1].Name)
	require.Equal(t, "2026-12-01", refs[1].CreateTime)
}
