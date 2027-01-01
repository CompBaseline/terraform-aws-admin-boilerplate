package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proposalFixture() proposedConcern {
	return proposedConcern{Sources: []int{1}, Categories: []string{"feedback/tooling"}, Title: "原因を表示する",
		Problem: "失敗時の出力に理由が無い。", Change: "失敗した手順と理由を表示する。"}
}

func Test_inspectProposal(t *testing.T) {
	t.Parallel()
	t.Run("承認された投稿者が予約した元 Issue を読む", func(t *testing.T) {
		t.Parallel()
		batch := strings.Repeat("a", 64)
		body := proposalBodies([]proposedConcern{proposalFixture()}, batch)[0]
		used := map[int]bool{}
		item := draftIssue{Number: 90, Body: body, Association: "MEMBER"}
		got, found, err := inspectProposal(item, used)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, 1, got.index)
		assert.Equal(t, map[int]bool{1: true}, used)
	})
}

func Test_proposalInputs(t *testing.T) {
	t.Parallel()
	t.Run("同じ提案の重複した起票結果を拒否する", func(t *testing.T) {
		t.Parallel()
		batch := strings.Repeat("a", 64)
		body := proposalBodies([]proposedConcern{proposalFixture()}, batch)[0]
		var data bytes.Buffer
		for _, n := range []int{90, 91} {
			require.NoError(t, json.NewEncoder(&data).Encode(draftIssue{Number: n, Body: body, Association: "MEMBER"}))
		}
		_, _, err := proposalInputs(data.Bytes(), batch)
		require.ErrorIs(t, err, errDraft)
	})
}

func Test_collectProposalInput(t *testing.T) {
	t.Parallel()
	t.Run("別の提案の予約を未処理候補から外す", func(t *testing.T) {
		t.Parallel()
		body := proposalBodies([]proposedConcern{proposalFixture()}, strings.Repeat("a", 64))[0]
		used := map[int]bool{}
		err := collectProposalInput(draftIssue{Number: 90, Body: body, Association: "OWNER"}, strings.Repeat("b", 64),
			nil, nil, used)
		require.NoError(t, err)
		assert.Equal(t, map[int]bool{1: true}, used)
	})
}

func Test_decodeProposals(t *testing.T) {
	t.Parallel()
	t.Run("公開できない自由記述を拒否する", func(t *testing.T) {
		t.Parallel()
		group := proposalFixture()
		group.Problem = "外部へのリンク https://example.com"
		raw, err := json.Marshal(map[string]any{"groups": []proposedConcern{group}})
		require.NoError(t, err)
		_, err = decodeProposals(string(raw))
		require.ErrorIs(t, err, errDraft)
	})
}

func Test_validProposalText(t *testing.T) {
	t.Parallel()
	t.Run("短い説明を受け付け根拠番号の本文混入を拒否する", func(t *testing.T) {
		t.Parallel()
		assert.True(t, validProposalText("理由を表示する。", 20))
		assert.False(t, validProposalText("理由は #3。", 20))
	})
}

func Test_validateConcern(t *testing.T) {
	t.Parallel()
	t.Run("元 Issue にない分類を拒否する", func(t *testing.T) {
		t.Parallel()
		group := proposalFixture()
		require.NoError(t, validateConcern(group, map[int][]string{1: {"feedback/tooling"}}))
		require.ErrorIs(t, validateConcern(group, map[int][]string{1: {"feedback/ai-misread"}}), errDraft)
	})
}

func Test_proposalBodies(t *testing.T) {
	t.Parallel()
	t.Run("最初に起票する案が後続の根拠を予約する", func(t *testing.T) {
		t.Parallel()
		a, b := proposalFixture(), proposalFixture()
		b.Sources = []int{2}
		bodies := proposalBodies([]proposedConcern{b, a}, strings.Repeat("a", 64))
		require.Len(t, bodies, 2)
		assert.Contains(t, bodies[0], proposalReserveMarker+"1,2 -->")
		assert.Contains(t, bodies[0], "\n- #2\n")
		assert.NotContains(t, bodies[0], "\n- #1\n")
	})
}

func Test_publishProposals(t *testing.T) {
	t.Parallel()
	t.Run("応答を失っても既存の案を再利用して後続案だけを起票する", func(t *testing.T) {
		t.Parallel()
		a, b := proposalFixture(), proposalFixture()
		b.Sources = []int{2}
		raw, err := json.Marshal(map[string]any{"groups": []proposedConcern{a, b}})
		require.NoError(t, err)
		var saved []draftIssue
		run := func(stdin []byte, tool string, args ...string) ([]byte, error) {
			switch args[0] {
			case "remote":
				return []byte("https://github.com/owner/repo"), nil
			case "repo":
				return []byte("PUBLIC"), nil
			case "api":
				feed := bytes.NewBuffer(integrationDraftSourcesFixture(t, ""))
				for _, item := range saved {
					require.NoError(t, json.NewEncoder(feed).Encode(item))
				}
				return feed.Bytes(), nil
			case "issue":
				n := 90 + len(saved)
				require.Equal(t, "gh", tool)
				saved = append(saved, draftIssue{Number: n, Body: string(stdin), Title: args[5], Association: "MEMBER"})
				if n == 90 {
					return nil, errDraft
				}
				return fmt.Appendf(nil, "https://github.com/owner/repo/issues/%d", n), nil
			default:
				t.Fatalf("想定外の呼び出し: %v", args)
				return nil, nil
			}
		}
		var out bytes.Buffer
		require.ErrorIs(t, publishProposals(string(raw), run, &out), errDraft)
		require.Len(t, saved, 1)
		require.NoError(t, publishProposals(string(raw), run, &out))
		require.Len(t, saved, 2)
		assert.Contains(t, out.String(), "#90 を再利用")
		assert.Contains(t, out.String(), "#91 を作成")
	})
}

func Test_checkProposalPlan(t *testing.T) {
	t.Parallel()
	t.Run("保存済みの本文が変わった場合は再利用を拒否する", func(t *testing.T) {
		t.Parallel()
		group := proposalFixture()
		bodies := proposalBodies([]proposedConcern{group}, strings.Repeat("a", 64))
		prior := map[int]priorProposal{1: {total: 1, issue: draftIssue{
			Title: "[feedback integration] " + group.Title, Body: "変わった本文",
		}}}
		require.ErrorIs(t, checkProposalPlan([]proposedConcern{group}, bodies, nil, prior), errDraft)
	})
}

func Test_createProposal(t *testing.T) {
	t.Parallel()
	t.Run("統合案と根拠の分類ラベルを付ける", func(t *testing.T) {
		t.Parallel()
		group := proposalFixture()
		run := func(stdin []byte, _ string, args ...string) ([]byte, error) {
			assert.Equal(t, "検証済みの本文", string(stdin))
			assert.Contains(t, args, integrationLabel)
			assert.Contains(t, args, group.Categories[0])
			return []byte("https://github.com/owner/repo/issues/90"), nil
		}
		n, err := createProposal(run, "owner/repo", group, "検証済みの本文")
		require.NoError(t, err)
		assert.Equal(t, 90, n)
	})
}
